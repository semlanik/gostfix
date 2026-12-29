/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"gostfix/auth"
	"gostfix/config"
	"gostfix/db"
	"gostfix/delivery"
	"gostfix/internal/build"
	"gostfix/lmtp"
	"gostfix/sasl"
	"gostfix/scanner"
	"gostfix/service"
	"gostfix/vmailbox"
	"gostfix/web"

	"github.com/pkg/profile"
)

type GostfixEngine struct {
	mu       sync.RWMutex
	services []service.NanoService
	stats    []*service.NanoServiceStats
	cleanup  func()
	// background runs beside the services, which don't wait for it.
	background func(ctx context.Context)
}

// NewGostfixEngineWithServices creates an engine managing the supplied NanoServices.
func NewGostfixEngineWithServices(services ...service.NanoService) *GostfixEngine {
	stats := make([]*service.NanoServiceStats, len(services))
	for i, s := range services {
		stats[i] = &service.NanoServiceStats{
			Name:   s.ServiceName(),
			Status: service.NanoServiceStatus_NanoServiceStopped,
		}
	}
	return &GostfixEngine{
		services: services,
		stats:    stats,
	}
}

func NewGostfixEngine() (*GostfixEngine, error) {
	cfg := config.ConfigInstance()
	serviceCfg, err := config.LoadServiceConfig(cfg.ServiceConfigPath, os.Args)
	if err != nil {
		return nil, fmt.Errorf("unable to load service config: %w", err)
	}

	dbCfg, ok := serviceCfg.Databases["gostfix"]
	if !ok {
		return nil, fmt.Errorf("database config 'gostfix' not found in %s", cfg.ServiceConfigPath)
	}

	var storageOpts []db.StorageOption
	storageOpts = append(storageOpts,
		db.WithAttachmentsPath(cfg.AttachmentsPath),
		db.WithVMailboxBase(cfg.VMailboxBase),
		db.WithSingleMailbox(cfg.MailboxMode == config.MailboxModeSingle),
		db.WithEncryptionForbidden(cfg.EncryptionForbidden),
	)

	var vm vmailbox.VMailboxUtil
	if strings.HasSuffix(cfg.VMailboxMaps, ".lmdb") {
		vm = vmailbox.NewVMailboxLMDB()
		if err := vm.Open(cfg.VMailboxMaps); err != nil {
			return nil, fmt.Errorf("unable to open virtual mailbox map %s: %w", cfg.VMailboxMaps, err)
		}
		storageOpts = append(storageOpts, db.WithVMailbox(vm))
	}

	storage, err := db.NewStorage(dbCfg, storageOpts...)
	if err != nil {
		if vm != nil {
			_ = vm.Close()
		}
		return nil, fmt.Errorf("unable to initialize storage: %w", err)
	}

	authenticator, err := auth.NewAuthenticator(dbCfg, cfg.WebSessionExpireTime)
	if err != nil {
		if vm != nil {
			_ = vm.Close()
		}
		return nil, fmt.Errorf("unable to initialize authenticator: %w", err)
	}

	receivers, err := newReceivers(cfg, storage)
	if err != nil {
		if vm != nil {
			_ = vm.Close()
		}
		return nil, fmt.Errorf("unable to initialize mail delivery: %w", err)
	}

	saslService := sasl.NewSaslServerWithAuth(authenticator, "127.0.0.1:"+cfg.SASLPort)

	e := &GostfixEngine{background: func(ctx context.Context) {
		var wg sync.WaitGroup
		wg.Go(func() { ensureIndexes(ctx, storage.EnsureIndexes) })
		wg.Go(func() { storage.RunConversions(ctx) })
		wg.Go(func() { storage.RunRemovals(ctx) })
		wg.Go(func() { storage.RunAddressSync(ctx) })
		wg.Wait()
	}}
	if vm != nil {
		e.cleanup = func() { _ = vm.Close() }
	}

	webServer, err := web.NewServerWithDeps(web.ServerDeps{
		Config:        cfg,
		Storage:       storage,
		Authenticator: authenticator,
		Scanner:       receivers,
		Watcher:       e,
		TemplatesDir:  "data/templates",
		StaticDir:     "data",
	})
	if err != nil {
		if vm != nil {
			_ = vm.Close()
		}
		return nil, fmt.Errorf("unable to initialize web server: %w", err)
	}

	e.services = []service.NanoService{saslService}
	for _, receiver := range receivers {
		e.services = append(e.services, receiver)
	}
	e.services = append(e.services, webServer)
	e.stats = make([]*service.NanoServiceStats, len(e.services))
	for i, s := range e.services {
		e.stats[i] = &service.NanoServiceStats{
			Name:   s.ServiceName(),
			Status: service.NanoServiceStatus_NanoServiceStopped,
		}
	}
	return e, nil
}

// ensureIndexes only reports an error: everything works without the indexes, and
// the next start creates what is missing.
func ensureIndexes(ctx context.Context, ensure func(context.Context) error) {
	if err := ensure(ctx); err != nil && ctx.Err() == nil {
		log.Printf("Mail lists will be slow: %v", err)
	}
}

// newReceivers returns everything that takes mail from postfix.
func newReceivers(cfg *config.GostfixConfig, storage *db.Storage) (delivery.Receivers, error) {
	inbox, err := delivery.NewInbox(storage, cfg.AttachmentsPath, cfg.RecipientDelimiter)
	if err != nil {
		return nil, err
	}
	if cfg.LMTPPort != "" {
		return delivery.Receivers{
			scanner.NewMailImporter(storage, inbox), // of mail from the time before
			lmtp.NewServer(inbox, "127.0.0.1:"+cfg.LMTPPort, cfg.MyDomain, lmtp.MaxMessage(cfg.MessageSizeLimit)),
		}, nil
	}
	mailScanner, err := scanner.NewMailScanner(storage, inbox)
	if err != nil {
		return nil, err
	}
	return delivery.Receivers{mailScanner}, nil
}

// Run starts all services and blocks until a SIGINT/SIGTERM is received or a
// service ends.
func (e *GostfixEngine) Run() error {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)

	stopCh := make(chan struct{})
	go func() {
		sig := <-sigs
		log.Printf("Exit by signal %v", sig)
		close(stopCh)
	}()

	return e.RunUntil(stopCh)
}

// RunUntil starts all services and shuts them down cleanly when stopCh is closed.
// They need each other, so a service that ends before ends all of them, and is the
// error. The container is started again then.
func (e *GostfixEngine) RunUntil(stopCh <-chan struct{}) error {
	var wg sync.WaitGroup
	ended := make(chan error, len(e.services))
	for i, s := range e.services {
		wg.Add(1)
		go func(idx int, svc service.NanoService) {
			defer wg.Done()
			e.setServiceStatus(idx, svc.ServiceName(), service.NanoServiceStatus_NanoServiceRunning, "")
			log.Printf("Running %s", svc.ServiceName())
			svc.Run()
			errMsg := svc.Error()
			status := service.NanoServiceStatus_NanoServiceStopped
			if errMsg != "" {
				status = service.NanoServiceStatus_NanoServiceError
			}
			e.setServiceStatus(idx, svc.ServiceName(), status, errMsg)
			if errMsg == "" {
				log.Printf("%s is stopped", svc.ServiceName())
				ended <- fmt.Errorf("%s stopped", svc.ServiceName())
			} else {
				log.Printf("%s is stopped: %s", svc.ServiceName(), errMsg)
				ended <- fmt.Errorf("%s: %s", svc.ServiceName(), errMsg)
			}
		}(i, s)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if e.background != nil {
		wg.Go(func() { e.background(ctx) })
	}

	log.Printf("Server is running")
	var err error
	select {
	case <-stopCh:
	case err = <-ended:
	}

	log.Printf("Server is stopping")
	cancel()
	// At once: some wait a few seconds for what is running.
	for _, s := range e.services {
		wg.Go(s.Stop)
	}
	wg.Wait()
	if e.cleanup != nil {
		e.cleanup()
	}
	log.Printf("Server shutdown")
	return err
}

func (e *GostfixEngine) setServiceStatus(idx int, name string, status service.NanoServiceStatus, errMsg string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if idx >= 0 && idx < len(e.stats) {
		e.stats[idx] = &service.NanoServiceStats{
			Name:   name,
			Status: status,
			Error:  errMsg,
		}
	}
}

func (e *GostfixEngine) ReadStats() []*service.NanoServiceStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	result := make([]*service.NanoServiceStats, len(e.stats))
	for i, st := range e.stats {
		if st != nil {
			result[i] = &service.NanoServiceStats{
				Name:   st.Name,
				Status: st.Status,
				Error:  st.Error,
				UpTime: st.UpTime,
			}
		}
	}
	return result
}

// parseArgs handles the command line. done tells that there is nothing left to do.
func parseArgs(args []string, out io.Writer) (profile, done bool, err error) {
	flags := flag.NewFlagSet("gostfix", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.BoolVar(&profile, "profile", false, "enable CPU profiling")
	version := flags.Bool("version", false, "print the version and exit")
	asJSON := flags.Bool("json", false, "print the version as JSON, only with -version")
	if err := flags.Parse(args); err != nil {
		return false, false, err
	}
	if *version {
		return false, true, build.WriteVersion(out, "gostfix", *asJSON)
	}
	if *asJSON {
		err = errors.New("-json needs -version")
		fmt.Fprintln(out, err)
	}
	return profile, false, err
}

func main() { os.Exit(run()) }

// run returns the exit code, so that the deferred calls aren't left out.
func run() int {
	var out bytes.Buffer
	enableProfile, done, err := parseArgs(os.Args[1:], &out)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(os.Stderr, out.String())
		return 2
	}
	fmt.Print(out.String())
	if err != nil || done {
		return 0
	}

	if enableProfile {
		defer profile.Start().Stop()
	}

	log.Printf("gostfix %s", build.ThisBuild())
	engine, err := NewGostfixEngine()
	if err != nil {
		log.Printf("Unable to initialize gostfix engine: %v", err)
		return 1
	}
	if err := engine.Run(); err != nil {
		log.Printf("gostfix ends: %v", err)
		return 1
	}
	return 0
}
