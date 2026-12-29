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
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const LMDBDriverName = "LMDB"

// compareData looks only at the addresses.
func compareData(v VMailboxUtil, expectedData []string) error {
	owners, err := v.ReadAll()
	if err != nil {
		return fmt.Errorf("failed to read data: %w", err)
	}
	if data := slices.Sorted(maps.Keys(owners)); !slices.Equal(data, expectedData) {
		return fmt.Errorf("expected: %v, actual: %v", expectedData, data)
	}
	return nil
}

func copyFile(from, to string) error {
	fileFrom, err := os.Open(from)
	if err != nil {
		return err
	}
	defer fileFrom.Close()

	fileTo, err := os.Create(to)
	if err != nil {
		return err
	}
	defer fileTo.Close()

	_, err = io.Copy(fileTo, fileFrom)
	return err
}

func copyReferenceData(t *testing.T, v VMailboxUtil, testFile string) {
	t.Helper()
	testFileInitial := "testdata/testreference.lmdb"

	if err := v.Open(testFileInitial); err != nil {
		t.Fatalf("Open reference failed: %v", err)
	}
	if err := compareData(v, []string{"test1", "test2", "test3"}); err != nil {
		_ = v.Close()
		t.Fatalf("reference data mismatch: %v", err)
	}
	if err := v.Close(); err != nil {
		t.Fatalf("Close reference failed: %v", err)
	}

	if err := copyFile(testFileInitial, testFile); err != nil {
		t.Fatalf("copyFile failed: %v", err)
	}
}

func TestOpen(t *testing.T) {
	v := NewVMailboxLMDB()
	testFile := filepath.Join(t.TempDir(), "testopen.lmdb")

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed: %v", LMDBDriverName, testFile, err)
	}
	defer v.Close()

	if _, err := os.Stat(testFile); err != nil {
		t.Fatalf("%s: resulting file %s does not exist: %v", LMDBDriverName, testFile, err)
	}
}

func TestOpenExisting(t *testing.T) {
	v := NewVMailboxLMDB()
	testFile := filepath.Join(t.TempDir(), "existing.lmdb")
	if err := copyFile("testdata/testopenexising.lmdb", testFile); err != nil {
		t.Fatalf("copyFile failed: %v", err)
	}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed: %v", LMDBDriverName, testFile, err)
	}
	defer v.Close()
}

func TestAdd(t *testing.T) {
	v := NewVMailboxLMDB()
	testFile := filepath.Join(t.TempDir(), "testadd.lmdb")
	testData := []string{"test3", "test1", "test2", "test2"}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed: %v", LMDBDriverName, testFile, err)
	}
	defer v.Close()

	for _, data := range testData {
		if err := v.Add(data, "owner"); err != nil {
			t.Errorf("%s: Add(%s) failed: %v", LMDBDriverName, data, err)
		}
	}

	if err := compareData(v, []string{"test1", "test2", "test3"}); err != nil {
		t.Errorf("%s: Add failed: %s", LMDBDriverName, err)
	}
}

func TestRemove(t *testing.T) {
	v := NewVMailboxLMDB()
	testFile := filepath.Join(t.TempDir(), "testremove.lmdb")
	copyReferenceData(t, v, testFile)

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed: %v", LMDBDriverName, testFile, err)
	}
	defer v.Close()

	if err := v.Remove("test2"); err != nil {
		t.Errorf(`%s: Remove("test2") failed: %v`, LMDBDriverName, err)
	} else if err := compareData(v, []string{"test1", "test3"}); err != nil {
		t.Errorf("%s: Remove failed: %s", LMDBDriverName, err)
	}

	if err := v.Remove("test2"); err == nil {
		t.Errorf(`%s: Remove("test2") 2nd time should fail`, LMDBDriverName)
	} else if err := compareData(v, []string{"test1", "test3"}); err != nil {
		t.Errorf("%s: Remove failed: %s", LMDBDriverName, err)
	}

	if err := v.Remove("test3"); err != nil {
		t.Errorf(`%s: Remove("test3") failed: %v`, LMDBDriverName, err)
	} else if err := compareData(v, []string{"test1"}); err != nil {
		t.Errorf("%s: Remove failed: %s", LMDBDriverName, err)
	}
}

func TestSync(t *testing.T) {
	v := NewVMailboxLMDB()
	testFile := filepath.Join(t.TempDir(), "testensureconsistency.lmdb")
	copyReferenceData(t, v, testFile)

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed: %v", LMDBDriverName, testFile, err)
	}
	defer v.Close()

	// The values of the reference are those of an older gostfix.
	for _, owners := range []map[string]string{
		{"test1": "test1", "test2": "test1", "test3": "test3", "test4": "test3"},
		{"test1": "test1", "test3": "test3", "test4": "test3"},
		{"test3": "test1", "test6": "test1", "test7": "test7"},
		{},
	} {
		if _, err := v.Sync(func() (map[string]string, error) { return owners, nil }); err != nil {
			t.Errorf("%s: Sync(%v): %v", LMDBDriverName, owners, err)
		}
		if got, err := v.ReadAll(); err != nil || !maps.Equal(got, owners) {
			t.Errorf("%s: %v, %v, want %v", LMDBDriverName, got, err, owners)
		}
	}
}

func TestInvalidOpenAndUninitialized(t *testing.T) {
	v := NewVMailboxLMDB()

	// Operations before Open must error
	if err := v.Add("a@b.com", "a@b.com"); err == nil {
		t.Error("Add before Open should fail")
	}
	if err := v.Remove("a@b.com"); err == nil {
		t.Error("Remove before Open should fail")
	}
	if _, err := v.ReadAll(); err == nil {
		t.Error("ReadAll before Open should fail")
	}
	if _, err := v.Sync(func() (map[string]string, error) { return nil, nil }); err == nil {
		t.Error("Sync before Open should fail")
	}

	// Failed Open must leave instance clean so subsequent Open succeeds
	if err := v.Open(filepath.Join(t.TempDir(), "missing-dir", "db.lmdb")); err == nil {
		t.Fatal("Open in missing directory should fail")
	}

	testFile := filepath.Join(t.TempDir(), "ok.lmdb")
	if err := v.Open(testFile); err != nil {
		t.Fatalf("Open after failed Open should succeed: %v", err)
	}
	defer v.Close()

	if err := v.Open(testFile); err == nil {
		t.Fatalf("Open(%s) should fail second time", testFile)
	}
}

func TestInvalidClose(t *testing.T) {
	v := NewVMailboxLMDB()
	if err := v.Close(); err == nil {
		t.Fatal("Close before Open should fail")
	}

	testFile := filepath.Join(t.TempDir(), "close.lmdb")
	if err := v.Open(testFile); err != nil {
		t.Fatalf("Open(%s) failed: %v", testFile, err)
	}
	if err := v.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := v.Close(); err == nil {
		t.Fatal("Close should fail second time")
	}
}

func TestContains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contains.lmdb")
	if _, err := Contains(path, "test1"); err == nil {
		t.Error("no error for a missing file")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the file was created")
	}
	if err := copyFile("testdata/testreference.lmdb", path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	for email, want := range map[string]bool{"test1": true, "test4": false, "": false} {
		if found, err := Contains(path, email); found != want || email != "" && err != nil {
			t.Errorf("Contains(%q) = %v, %v", email, found, err)
		}
	}
}
