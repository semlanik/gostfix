/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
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

package vmailbox

import (
	"errors"
	"sync"

	"github.com/PowerDNS/lmdb-go/lmdb"
	unix "golang.org/x/sys/unix"
)

// vMailboxLMDB follows the locking protocol of the Postfix lmdb_table(5): LMDB's
// own locks are disabled and every transaction holds a whole-file fcntl lock.
// fcntl locks don't exclude threads of one process, hence the mutex.
type vMailboxLMDB struct {
	mu  sync.Mutex
	dbi lmdb.DBI
	env *lmdb.Env
}

func NewVMailboxLMDB() VMailboxUtil {
	return &vMailboxLMDB{}
}

func (v *vMailboxLMDB) Open(mailbox string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.env != nil {
		return errors.New("environment already initialized")
	}

	env, err := lmdb.NewEnv()
	if err != nil {
		return err
	}

	if err = env.Open(mailbox, lmdb.NoSubdir|lmdb.NoLock, 0644); err != nil {
		_ = env.Close()
		return err
	}

	var dbi lmdb.DBI
	err = withFileLock(env, unix.F_WRLCK, func() error {
		return env.Update(func(txn *lmdb.Txn) error {
			var openErr error
			dbi, openErr = txn.OpenRoot(0)
			return openErr
		})
	})
	if err != nil {
		_ = env.Close()
		return err
	}

	v.env = env
	v.dbi = dbi
	return nil
}

func (v *vMailboxLMDB) Remove(email string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	return withFileLock(v.env, unix.F_WRLCK, func() error {
		return v.env.Update(func(txn *lmdb.Txn) error {
			return txn.Del(v.dbi, []byte(email), nil)
		})
	})
}

func (v *vMailboxLMDB) Add(email, owner string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	return withFileLock(v.env, unix.F_WRLCK, func() error {
		return v.env.Update(func(txn *lmdb.Txn) error {
			return txn.Put(v.dbi, []byte(email), []byte(owner), 0)
		})
	})
}

func (v *vMailboxLMDB) ReadAll() (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.env == nil {
		return nil, errors.New("environment is not initialized")
	}

	owners := map[string]string{}
	err := withFileLock(v.env, unix.F_RDLCK, func() error {
		return v.env.View(func(txn *lmdb.Txn) error {
			cur, err := txn.OpenCursor(v.dbi)
			if err != nil {
				return err
			}
			defer cur.Close()

			for {
				k, value, err := cur.Get(nil, nil, lmdb.Next)
				if lmdb.IsNotFound(err) {
					return nil
				}
				if err != nil {
					return err
				}
				owners[string(k)] = string(value)
			}
		})
	})
	if err != nil {
		return nil, err
	}
	return owners, nil
}

func (v *vMailboxLMDB) Sync(owners func() (map[string]string, error)) (corrected int, err error) {
	// Before owners: an address that is added meanwhile isn't in existing then, and stays.
	existing, err := v.ReadAll()
	if err != nil {
		return 0, err
	}
	wanted, err := owners()
	if err != nil {
		return 0, err
	}
	for email, owner := range wanted {
		if found, ok := existing[email]; ok && found == owner {
			continue
		}
		if err := v.Add(email, owner); err != nil {
			return corrected, err
		}
		corrected++
	}
	for email := range existing {
		if _, ok := wanted[email]; ok {
			continue
		}
		if err := v.Remove(email); lmdb.IsNotFound(err) {
			continue // somebody else removed it meanwhile
		} else if err != nil {
			return corrected, err
		}
		corrected++
	}
	return corrected, nil
}

func (v *vMailboxLMDB) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	err := v.env.Close()
	v.env = nil
	return err
}

// Contains looks for an address in the file of the map without changing anything.
func Contains(path, email string) (bool, error) {
	env, err := lmdb.NewEnv()
	if err != nil {
		return false, err
	}
	defer env.Close()
	if err := env.Open(path, lmdb.NoSubdir|lmdb.NoLock|lmdb.Readonly, 0); err != nil {
		return false, err
	}
	found := false
	err = withFileLock(env, unix.F_RDLCK, func() error {
		return env.View(func(txn *lmdb.Txn) error {
			dbi, err := txn.OpenRoot(0)
			if err != nil {
				return err
			}
			_, err = txn.Get(dbi, []byte(email))
			found = err == nil
			if lmdb.IsNotFound(err) {
				return nil
			}
			return err
		})
	})
	return found, err
}

func withFileLock(env *lmdb.Env, lockType int16, f func() error) error {
	fd, err := env.FD()
	if err != nil {
		return err
	}
	if err := unix.FcntlFlock(fd, unix.F_SETLKW, &unix.Flock_t{Type: lockType}); err != nil {
		return err
	}
	defer func() {
		_ = unix.FcntlFlock(fd, unix.F_SETLK, &unix.Flock_t{Type: unix.F_UNLCK})
	}()
	return f()
}
