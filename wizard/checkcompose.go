package wizard

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"gostfix/config"
)

// checkServiceConfig compares the database address of gostfix.json.
func checkServiceConfig(got, want []byte) error {
	if len(got) == 0 {
		return errors.New("the file is empty")
	}
	var gotConfig, wantConfig config.ServiceConfig
	if err := json.Unmarshal(got, &gotConfig); err != nil {
		return fmt.Errorf("parse service config: %w", err)
	}
	if err := json.Unmarshal(want, &wantConfig); err != nil {
		return fmt.Errorf("parse expected service config: %w", err)
	}

	var errs []error
	gotDB, gotOK := gotConfig.Databases["gostfix"]
	wantDB, wantOK := wantConfig.Databases["gostfix"]
	if !wantOK {
		return errors.New("expected service config has no gostfix database")
	}
	if !gotOK {
		errs = append(errs, errors.New("gostfix database is missing"))
	} else {
		if gotDB.Type != wantDB.Type {
			errs = append(errs, fmt.Errorf("gostfix database type is %q, want %q", gotDB.Type, wantDB.Type))
		}
		gotAddress := gotDB.Internal
		if gotConfig.UseExternalConfig {
			gotAddress = gotDB.External
		}
		wantAddress := wantDB.Internal
		if wantConfig.UseExternalConfig {
			wantAddress = wantDB.External
		}
		if gotAddress.Host != wantAddress.Host || gotAddress.Port != wantAddress.Port {
			errs = append(errs, fmt.Errorf("gostfix database address is %s:%d, want %s:%d", gotAddress.Host, gotAddress.Port, wantAddress.Host, wantAddress.Port))
		}
	}
	return errors.Join(errs...)
}

// checkCompose makes sure that compose.yaml has everything of the rendered file
// want that gostfix needs. Additions and other host ports are fine.
func checkCompose(got, want []byte) error {
	if len(got) == 0 {
		return errors.New("the file is empty")
	}
	var wantDoc composeDoc
	gotDoc, err := readCompose(got)
	if err != nil {
		return fmt.Errorf("parse compose file: %w", err)
	}
	if err := yaml.Unmarshal(want, &wantDoc); err != nil {
		return fmt.Errorf("parse expected compose file: %w", err)
	}

	var errs []error
	for _, name := range slices.Sorted(maps.Keys(wantDoc.Services)) {
		wantService := wantDoc.Services[name]
		gotService, ok := gotDoc.Services[name]
		if !ok {
			errs = append(errs, fmt.Errorf("service %s is missing", name))
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(wantService.Environment)) {
			value := wantService.Environment[key]
			gotValue, ok := gotService.Environment[key]
			if !ok {
				errs = append(errs, fmt.Errorf("service %s environment %s is missing", name, key))
			} else if gotValue != value {
				errs = append(errs, fmt.Errorf("service %s environment %s is %q, want %q", name, key, gotValue, value))
			}
		}
		for _, host := range wantService.ExtraHosts {
			if !slices.Contains(gotService.ExtraHosts, host) {
				errs = append(errs, fmt.Errorf("service %s extra host %q is missing", name, host))
			}
		}
		for _, secret := range wantService.Secrets {
			if !slices.Contains(gotService.Secrets, secret) {
				errs = append(errs, fmt.Errorf("service %s secret %q is missing", name, secret))
			}
		}
		for _, wantVolume := range wantService.Volumes {
			found := false
			for _, gotVolume := range gotService.Volumes {
				if gotVolume.Target != wantVolume.Target {
					continue
				}
				found = true
				if gotVolume.Type != wantVolume.Type {
					errs = append(errs, fmt.Errorf("service %s volume %s type is %q, want %q", name, wantVolume.Target, gotVolume.Type, wantVolume.Type))
				}
				if gotVolume.Source != wantVolume.Source {
					errs = append(errs, fmt.Errorf("service %s volume %s source is %q, want %q", name, wantVolume.Target, gotVolume.Source, wantVolume.Source))
				}
				if gotVolume.ReadOnly != wantVolume.ReadOnly {
					errs = append(errs, fmt.Errorf("service %s volume %s read_only is %t, want %t", name, wantVolume.Target, gotVolume.ReadOnly, wantVolume.ReadOnly))
				}
			}
			if !found {
				errs = append(errs, fmt.Errorf("service %s volume %s is missing", name, wantVolume.Target))
			}
		}
		if (gotService.Entrypoint == nil) != (wantService.Entrypoint == nil) || !slices.Equal(gotService.Entrypoint, wantService.Entrypoint) {
			errs = append(errs, fmt.Errorf("service %s entrypoint is %v, want %v", name, gotService.Entrypoint, wantService.Entrypoint))
		}
		if gotService.Hostname != wantService.Hostname {
			errs = append(errs, fmt.Errorf("service %s hostname is %q, want %q", name, gotService.Hostname, wantService.Hostname))
		}
		for _, dependency := range slices.Sorted(maps.Keys(wantService.DependsOn)) {
			if _, ok := gotService.DependsOn[dependency]; !ok {
				errs = append(errs, fmt.Errorf("service %s dependency %s is missing", name, dependency))
			}
		}
		for _, wantPort := range wantService.Ports {
			containerPort := portContainer(wantPort)
			found := false
			for _, gotPort := range gotService.Ports {
				if portContainer(gotPort) == containerPort {
					found = true
					break
				}
			}
			if !found {
				errs = append(errs, fmt.Errorf("service %s container port %s is not published", name, containerPort))
			}
		}
		if name == serviceGostfix && gotService.Image != wantService.Image {
			errs = append(errs, fmt.Errorf("service gostfix image is %q, want %q", gotService.Image, wantService.Image))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(wantDoc.Secrets)) {
		wantSecret := wantDoc.Secrets[name]
		gotSecret, ok := gotDoc.Secrets[name]
		if !ok {
			errs = append(errs, fmt.Errorf("secret %s is missing", name))
		} else if gotSecret.File != wantSecret.File {
			errs = append(errs, fmt.Errorf("secret %s file is %q, want %q", name, gotSecret.File, wantSecret.File))
		}
	}
	return errors.Join(errs...)
}

func portContainer(port string) string {
	if i := strings.LastIndex(port, ":"); i >= 0 {
		return port[i+1:]
	}
	return port
}
