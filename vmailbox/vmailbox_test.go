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
	"io"
	"os"
	"reflect"
	"testing"

	"github.com/PowerDNS/lmdb-go/lmdb"
)

const LMDBDriverName = "LMDB"

// Debug method for internal testing
func (v *vMailboxLMDB) readAll() ([]string, error) {
	if v.env == nil {
		return nil, errors.New("environment is not initialized")
	}

	var result []string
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
			result = append(result, string(k))
		}
	})

	return result, err
}

func compareData(v VMailboxUtil, expectedData []string) error {
	l := v.(*vMailboxLMDB)
	if l != nil {
		data, err := l.readAll()
		if err != nil {
			errStr := fmt.Sprintf("Failed to read data, %v", err)
			return errors.New(errStr)
		}

		if data == nil {
			data = []string{}
		}

		if expectedData == nil {
			expectedData = []string{}
		}

		if !reflect.DeepEqual(data, expectedData) {
			errStr := fmt.Sprintf("TestAdd expected: %v, actual: %v are not equal",
				expectedData, data)
			return errors.New(errStr)
		}
		return nil
	}

	return errors.New("Unknown implementation")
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

	buf := make([]byte, 1024*1024*1024)
	for {
		n, err := fileFrom.Read(buf)
		if err != nil && err != io.EOF {
			return err
		}
		if n == 0 {
			break
		}

		if _, err := fileTo.Write(buf[:n]); err != nil {
			return err
		}
	}

	return nil
}

func copyReferenceData(v VMailboxUtil, testFile string) error {
	testFileInitial := "testdata/testreference.lmdb"

	if err := v.Open(testFileInitial); err != nil {
		return err
	}
	defer v.Close()

	if err := compareData(v, []string{"test1", "test2", "test3"}); err != nil {
		return err
	}

	if err := copyFile(testFileInitial, testFile); err != nil {
		return err
	}
	return nil
}

func TestOpen(t *testing.T) {
	testOpen(t, NewVMailboxLMDB(), LMDBDriverName)
}

func testOpen(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testopen.lmdb"
	if _, err := os.Stat(testFile); err == nil {
		os.Remove(testFile)
	}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	defer v.Close()

	if _, err := os.Stat(testFile); err == nil {
		defer os.Remove(testFile)
	} else {
		t.Fatalf(`%s: Failed, resulting file %s do not exist %v`, driverName, testFile, err)
	}
}
func TestOpenExisting(t *testing.T) {
	testOpenExisting(t, NewVMailboxLMDB(), LMDBDriverName)
}

func testOpenExisting(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testopenexising.lmdb"
	if _, err := os.Stat(testFile); err != nil {
		t.Fatalf("%s: Missing test data file %v", driverName, testFile)
	}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	defer v.Close()
}
func TestAdd(t *testing.T) {
	testAdd(t, NewVMailboxLMDB(), LMDBDriverName)
}

func testAdd(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testadd.lmdb"

	if _, err := os.Stat(testFile); err == nil {
		os.Remove(testFile)
	}

	testData := []string{"test3", "test1", "test2", "test2"}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	defer v.Close()

	for _, data := range testData {
		if err := v.Add(data); err != nil {
			t.Errorf("%s: Add(%s) failed, %v", driverName, data, err)
		}
	}

	if err := compareData(v, []string{"test1", "test2", "test3"}); err != nil {
		t.Errorf("%s: Add failed: %s", driverName, err)
	}

	if _, err := os.Stat(testFile); err == nil {
		defer os.Remove(testFile)
	} else {
		t.Fatalf(`%s: Failed, resulting file %s do not exist %v`, driverName, testFile, err)
	}
}

func TestRemove(t *testing.T) {
	testRemove(t, NewVMailboxLMDB(), LMDBDriverName)
}

func testRemove(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testremove.lmdb"

	if err := copyReferenceData(v, testFile); err != nil {
		t.Fatalf("%s: Unable to copy the test data: %s", driverName, err)
	}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	defer v.Close()

	if err := v.Remove("test2"); err != nil {
		t.Errorf(`%s: Remove("test2") failed, %v`, driverName, err)
	} else if err := compareData(v, []string{"test1", "test3"}); err != nil {
		t.Errorf("%s: Remove failed: %s", driverName, err)
	}

	if err := v.Remove("test2"); err == nil {
		t.Errorf(`%s: Remove("test2") 2nd time should fail but it didn't`, driverName)
	} else if err := compareData(v, []string{"test1", "test3"}); err != nil {
		t.Errorf("%s: Remove failed: %s", driverName, err)
	}

	if err := v.Remove("test3"); err != nil {
		t.Errorf(`%s: Remove("test3") failed, %v`, driverName, err)
	} else if err := compareData(v, []string{"test1"}); err != nil {
		t.Errorf("%s: Remove failed: %s", driverName, err)
	}

	if _, err := os.Stat(testFile); err == nil {
		defer os.Remove(testFile)
	} else {
		t.Errorf(`%s: Failed, resulting file %s do not exist %v`, driverName, testFile, err)
	}
}

func TestEnsureConsistency(t *testing.T) {
	testEnsureConsistency(t, NewVMailboxLMDB(), LMDBDriverName)
}

func testEnsureConsistency(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testensureconsistency.lmdb"

	if err := copyReferenceData(v, testFile); err != nil {
		t.Fatalf("%s: Unable to copy the test data: %s", driverName, err)
	}

	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	defer v.Close()

	consistentSet := []string{"test1", "test2", "test3", "test4"}
	if err := v.EnsureConsistency(consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}
	if err := compareData(v, consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}

	consistentSet = []string{"test1", "test3", "test4"}
	if err := v.EnsureConsistency(consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}
	if err := compareData(v, consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}

	consistentSet = []string{"test3", "test6", "test7"}
	if err := v.EnsureConsistency(consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}
	if err := compareData(v, consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}

	consistentSet = []string{}
	if err := v.EnsureConsistency(consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}
	if err := compareData(v, consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}

	consistentSet = nil
	if err := v.EnsureConsistency(consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}
	if err := compareData(v, consistentSet); err != nil {
		t.Errorf("%s: %v", driverName, err)
	}

	if _, err := os.Stat(testFile); err == nil {
		defer os.Remove(testFile)
	} else {
		t.Errorf(`%s: Failed, resulting file %s do not exist %v`, driverName, testFile, err)
	}
}

func TestInvalidOpen(t *testing.T) {
	testInvalidOpen(t, NewVMailboxLMDB(), "LMDB")
}

func testInvalidOpen(t *testing.T, v VMailboxUtil, driverName string) {
	testFile := "testdata/testopenexising.lmdb"
	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	if err := v.Open(testFile); err == nil {
		t.Fatalf("%s: Open(%s) should fail second time but it didn't", driverName,
			testFile)
	}

	testFile = "testdata/testopen.lmdb"
	if err := v.Open(testFile); err == nil {
		t.Fatalf("%s: Open(%s) should fail time but it didn't", driverName, testFile)
	}
}

func TestInvalidClose(t *testing.T) {
	testInvalidClose(t, NewVMailboxLMDB(), "LMDB")
}

func testInvalidClose(t *testing.T, v VMailboxUtil, driverName string) {
	if err := v.Close(); err == nil {
		t.Fatalf("%s: Close should fail, but it didn't", driverName)
	}

	testFile := "testdata/testopenexising.lmdb"
	if err := v.Open(testFile); err != nil {
		t.Fatalf("%s: Open(%s) failed, %v", driverName, testFile, err)
	}
	if err := v.Close(); err != nil {
		t.Fatalf("%s: Close failed, %v", driverName, err)
	}

	if err := v.Close(); err == nil {
		t.Fatalf("%s: Close should fail second time, but it didn't", driverName)
	}
}
