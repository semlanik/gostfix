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

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

type fakeFormatStore struct {
	calls    []string
	from, to int
	err      error
}

func (f *fakeFormatStore) Check(_ context.Context, want int, init bool) error {
	f.calls = append(f.calls, fmt.Sprint("check ", want, " ", init))
	return f.err
}

func (f *fakeFormatStore) Migrate(context.Context) (int, int, error) {
	f.calls = append(f.calls, "migrate")
	return f.from, f.to, f.err
}

func TestRunFormat(t *testing.T) {
	failed := errors.New("failed")
	for _, tt := range []struct {
		args string
		from int
		err  error
		call string // empty: refused
		out  string
	}{
		{args: "check-format", call: "check 0 false"},
		{args: "check-format -init", call: "check 0 true"},
		{args: "check-format -expect 2", call: "check 2 false"},
		{args: "check-format -init -useExternal -secrets /run/secrets", call: "check 0 true"},
		{args: "check-format", err: failed, call: "check 0 false"},
		{args: "check-format -expect 0"},
		{args: "check-format -expect x"},
		{args: "check-format -expect 2 -init"}, // would mark data with another format
		{args: "check-format other"},
		{args: "migrate", from: 1, call: "migrate", out: "from 1 to 3"},
		{args: "migrate", from: 3, call: "migrate", out: "3"},
		{args: "migrate", err: failed, call: "migrate"},
		{args: "migrate now"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			store := &fakeFormatStore{from: tt.from, to: 3, err: tt.err}
			var out bytes.Buffer
			err := runFormat(context.Background(), strings.Fields(tt.args), store, &out)
			if tt.call == "" {
				if err == nil || len(store.calls) != 0 {
					t.Errorf("accepted: %v, %v", store.calls, err)
				}
				return
			}
			if !errors.Is(err, tt.err) {
				t.Errorf("error = %v, want %v", err, tt.err)
			}
			if !reflect.DeepEqual(store.calls, []string{tt.call}) {
				t.Errorf("calls = %q, want %q", store.calls, tt.call)
			}
			if !strings.Contains(out.String(), tt.out) {
				t.Errorf("output = %q", out.String())
			}
		})
	}
}

func TestDispatch(t *testing.T) {
	noPassword := func() (string, error) { return "secret", nil }
	for _, tt := range []struct {
		args            string
		format, storage int    // how often they are opened
		call            string // of the format store
		fails           bool
	}{
		{args: "check-format -init", format: 1, call: "check 0 true"},
		{args: "check-format", format: 1, call: "check 0 false"},
		{args: "check-format -expect 1", format: 1, call: "check 1 false"},
		{args: "migrate", format: 1, call: "migrate"},
		{args: "email add alice@example.com a@example.com", storage: 1},
		{args: "", fails: true},
		{args: "user add", fails: true},
		{args: "other a b", fails: true},
	} {
		t.Run(tt.args, func(t *testing.T) {
			store := &fakeFormatStore{from: 1, to: 1}
			formats, storages := 0, 0
			var out bytes.Buffer
			err := dispatch(context.Background(), strings.Fields(tt.args),
				func() (formatStore, error) { formats++; return store, nil },
				func() (UserEmailManager, error) { storages++; return &fakeManager{}, nil },
				noPassword, strings.NewReader(""), &out)
			if (err != nil) != tt.fails {
				t.Errorf("err = %v\n%s", err, out.String())
			}
			if formats != tt.format || storages != tt.storage {
				t.Errorf("opened the format %d times and the storage %d times", formats, storages)
			}
			if got := strings.Join(store.calls, ", "); got != tt.call {
				t.Errorf("calls = %q, want %q", got, tt.call)
			}
		})
	}

	failed := errors.New("no database")
	for _, args := range []string{"migrate", "user rm alice@example.com"} {
		err := dispatch(context.Background(), strings.Fields(args),
			func() (formatStore, error) { return nil, failed }, func() (UserEmailManager, error) { return nil, failed },
			noPassword, strings.NewReader(""), &bytes.Buffer{})
		if !errors.Is(err, failed) {
			t.Errorf("%s: %v", args, err)
		}
	}
}
