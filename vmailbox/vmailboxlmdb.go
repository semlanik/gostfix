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
	"fmt"

	"github.com/PowerDNS/lmdb-go/lmdb"
)

type vMailboxLMDB struct {
	dbi lmdb.DBI
	env *lmdb.Env
}

func NewVMailboxLMDB() VMailboxUtil {
	return &vMailboxLMDB{}
}

func (v *vMailboxLMDB) Open(mailbox string) error {
	if v.env != nil {
		return errors.New("environment already initialized")
	}

	var err error
	v.env, err = lmdb.NewEnv()
	if err != nil {
		fmt.Printf("%s", err)
	}

	if err = v.env.Open(mailbox, lmdb.NoSubdir, 0644); err != nil {
		v.env.Close()
		return err
	}

	err = v.env.Update(func(txn *lmdb.Txn) (err error) {
		v.dbi, err = txn.OpenRoot(0)
		return err
	})

	if err != nil {
		v.env.Close()
		return err
	}

	return nil
}

func (v *vMailboxLMDB) Remove(email string) error {
	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	return v.env.Update(func(txn *lmdb.Txn) (err error) {
		return txn.Del(v.dbi, []byte(email), nil)
	})
}

func (v *vMailboxLMDB) Add(email string) error {
	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	return v.env.Update(func(txn *lmdb.Txn) (err error) {
		return txn.Put(v.dbi, []byte(email), []byte("noop"), 0)
	})
}

func (v *vMailboxLMDB) EnsureConsistency(knownEmails []string) error {
	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	var emails []string
	err := v.env.View(func(txn *lmdb.Txn) (err error) {
		cur, err := txn.OpenCursor(v.dbi)
		if err != nil {
			return err
		}
		defer cur.Close()

		for {
			k, _, err := cur.Get(nil, nil, lmdb.Next)
			if lmdb.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			emails = append(emails, string(k))
		}
	})

	if err != nil {
		return err
	}

	for _, known := range knownEmails {
		index := -1
		for i, existing := range emails {
			if existing == known {
				index = i
				break
			}
		}
		if index < 0 {
			if err = v.Add(known); err != nil {
				return err
			}
		} else {
			emails = append(emails[:index], emails[index+1:]...)
		}
	}

	for _, email := range emails {
		if err = v.Remove(email); err != nil {
			return err
		}
	}
	return nil
}

func (v *vMailboxLMDB) Close() error {
	if v.env == nil {
		return errors.New("environment is not initialized")
	}

	err := v.env.Close()
	v.env = nil

	return err
}
