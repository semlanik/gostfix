/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package utils

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFileAndDirectoryExists(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if !FileExists(filePath) {
		t.Errorf("FileExists(%q) = false, want true", filePath)
	}
	if FileExists(dir) {
		t.Errorf("FileExists(%q) = true for directory, want false", dir)
	}
	if FileExists(filepath.Join(dir, "missing")) {
		t.Errorf("FileExists on missing file = true, want false")
	}

	if !DirectoryExists(dir) {
		t.Errorf("DirectoryExists(%q) = false, want true", dir)
	}
	if DirectoryExists(filePath) {
		t.Errorf("DirectoryExists(%q) = true for regular file, want false", filePath)
	}
	if DirectoryExists(filepath.Join(dir, "missing")) {
		t.Errorf("DirectoryExists on missing dir = true, want false")
	}
}

func TestLockedFile(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "mbox")
	if err := os.WriteFile(filePath, []byte("mail content"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := OpenAndLockWait(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Fatal("OpenAndLockWait on missing file should fail")
	}

	lf, err := OpenAndLockWait(filePath)
	if err != nil {
		t.Fatalf("OpenAndLockWait: %v", err)
	}

	data, err := io.ReadAll(lf)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(data) != "mail content" {
		t.Errorf("Read = %q, want %q", string(data), "mail content")
	}

	if err := lf.Truncate(0); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if err := lf.CloseAndUnlock(); err != nil {
		t.Fatalf("CloseAndUnlock: %v", err)
	}

	after, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("ReadFile after truncate: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("expected empty file after truncate, got %q", string(after))
	}
}

func TestStartsWith(t *testing.T) {
	if !StartsWith("hello world", "hello") {
		t.Error("expected StartsWith to match prefix")
	}
	if StartsWith("hello world", "world") {
		t.Error("expected StartsWith not to match non-prefix")
	}
	if !StartsWith("abc", "") {
		t.Error("expected StartsWith to match empty prefix")
	}
}

func TestRemoveSubString(t *testing.T) {
	tests := []struct {
		name  string
		input string
		begin string
		end   string
		want  string
	}{
		{
			name:  "basic removal",
			input: "before<style>body{color:red}</style>after",
			begin: "<style",
			end:   "/style>",
			want:  "beforeafter",
		},
		{
			name:  "multiple occurrences",
			input: "a<style>1</style>b<style>2</style>c",
			begin: "<style",
			end:   "/style>",
			want:  "abc",
		},
		{
			name:  "missing end marker does not panic",
			input: "hello <style>unclosed",
			begin: "<style",
			end:   "/style>",
			want:  "hello <style>unclosed",
		},
		{
			name:  "utf8 multibyte characters",
			input: "Привет <head><title>Тест</title></head> мир",
			begin: "<head",
			end:   "/head>",
			want:  "Привет  мир",
		},
		{
			name:  "end marker before begin marker",
			input: "/style> middle <style>x</style> tail",
			begin: "<style",
			end:   "/style>",
			want:  "/style> middle  tail",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.input
			RemoveSubString(&got, tc.begin, tc.end)
			if got != tc.want {
				t.Errorf("RemoveSubString = %q, want %q", got, tc.want)
			}
		})
	}

	// Nil pointer safety
	RemoveSubString(nil, "<style", "/style>")
}

func TestSanitizeTags(t *testing.T) {
	input := `<HTML lang="en"><head><title>Hi</title></head><body class="x"><style>.a{}</style><p>Hello Привет</p></body></html>`
	SanitizeTags(&input)
	if input != `<p>Hello Привет</p>` {
		t.Errorf("SanitizeTags = %q, want %q", input, `<p>Hello Привет</p>`)
	}

	SanitizeTags(nil)
}

func TestRegExpUtils(t *testing.T) {
	r1 := RegExpUtilsInstance()
	r2 := RegExpUtilsInstance()
	if r1 != r2 {
		t.Fatal("RegExpUtilsInstance should return singleton")
	}

	if !r1.MailIndicator.MatchString("From sender@example.com Mon Jan  1 00:00:00 2025") {
		t.Error("MailIndicator should match mbox From line")
	}
	if r1.MailIndicator.MatchString("From: sender@example.com") {
		t.Error("MailIndicator should not match From: header")
	}

	m := r1.HeaderFinder.FindStringSubmatch("Date: Mon, 01 Jan 2025 12:34:56 +0000")
	if len(m) != 3 || m[1] != "Date" || m[2] != " Mon, 01 Jan 2025 12:34:56 +0000" {
		t.Errorf("HeaderFinder unexpected match: %#v", m)
	}

	if !r1.FoldingFinder.MatchString("   continued line") {
		t.Error("FoldingFinder should match indented folding line")
	}

	bm := r1.BoundaryFinder.FindStringSubmatch(`multipart/mixed; boundary="abc_123"; charset="utf-8"`)
	if len(bm) != 2 || bm[1] != "abc_123" {
		t.Errorf("BoundaryFinder unexpected match: %#v", bm)
	}

	if !r1.DomainChecker.MatchString("mail.example.com") {
		t.Error("DomainChecker should accept valid domain")
	}
	if r1.DomainChecker.MatchString("not a domain!") {
		t.Error("DomainChecker should reject invalid domain")
	}

	if !r1.EmailChecker.MatchString("alice.smith+tag@example.com") {
		t.Error("EmailChecker should accept valid email")
	}
	if r1.EmailChecker.MatchString("invalid email@example.com") {
		t.Error("EmailChecker should reject invalid email with space")
	}

	if !r1.FullNameChecker.MatchString("Alexey Edelev") {
		t.Error("FullNameChecker should accept valid full name")
	}
	if r1.FullNameChecker.MatchString(" ") {
		t.Error("FullNameChecker should reject whitespace-only name")
	}

	parts := r1.EncodedStringFinder.FindAllString("=?UTF-8?B?SGVsbG8=?= =?UTF-8?B?V29ybGQ=?=", -1)
	if len(parts) != 2 {
		t.Errorf("EncodedStringFinder should split consecutive encoded words, got %#v", parts)
	}
}
