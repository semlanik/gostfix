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

package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	template "html/template"
	"log"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	texttemplate "text/template"
)

const (
	IndexTemplateName      = "index.html"
	MailListTemplateName   = "maillist.html"
	DetailsTemplateName    = "details.html"
	ErrorTemplateName      = "error.html"
	LoginTemplateName      = "login.html"
	StatusLineTemplateName = "statusline.html"
	FoldersTemplateName    = "folders.html"
	MailNewTemplateName    = "mailnew.html"
	MailTemplateName       = "mailTemplate.eml"
	SignupTemplateName     = "signup.html"
	RegisterTemplateName   = "register.html"
	SettingsTemplateName   = "settings.html"
	AdminTemplateName      = "admin.html"
	CommonTemplateName     = "common.html"
)

type Templater struct {
	indexTemplate      *template.Template
	mailListTemplate   *template.Template
	detailsTemplate    *template.Template
	errorTemplate      *template.Template
	loginTemplate      *template.Template
	signupTemplate     *template.Template
	registerTemplate   *template.Template
	statusLineTemplate *template.Template
	foldersTemplate    *template.Template
	mailNewTemplate    *template.Template
	mailTemplate       *texttemplate.Template // not HTML
	settingsTemplate   *template.Template
}

// staticAddress finds the scripts and styles of a page.
var staticAddress = regexp.MustCompile(`"(/(?:js|css)/[^"?{]+)"`)

// NewTemplater adds a fingerprint of the content to the addresses of scripts and
// styles in staticDir. So browsers can't use an old copy after an update.
func NewTemplater(templatesPath, staticDir string) (*Templater, error) {
	load := func(name string) (*template.Template, error) {
		return parseTemplate(filepath.Join(templatesPath, name), staticDir)
	}

	index, err := load(IndexTemplateName)
	if err != nil {
		return nil, err
	}
	maillist, err := load(MailListTemplateName)
	if err != nil {
		return nil, err
	}
	details, err := load(DetailsTemplateName)
	if err != nil {
		return nil, err
	}
	errorTmpl, err := load(ErrorTemplateName)
	if err != nil {
		return nil, err
	}
	login, err := load(LoginTemplateName)
	if err != nil {
		return nil, err
	}
	statusLine, err := load(StatusLineTemplateName)
	if err != nil {
		return nil, err
	}
	folders, err := load(FoldersTemplateName)
	if err != nil {
		return nil, err
	}
	mailNew, err := load(MailNewTemplateName)
	if err != nil {
		return nil, err
	}
	mailTmpl, err := texttemplate.ParseFiles(filepath.Join(templatesPath, MailTemplateName))
	if err != nil {
		return nil, err
	}
	signup, err := load(SignupTemplateName)
	if err != nil {
		return nil, err
	}
	register, err := load(RegisterTemplateName)
	if err != nil {
		return nil, err
	}
	settings, err := load(SettingsTemplateName)
	if err != nil {
		return nil, err
	}

	return &Templater{
		indexTemplate:      index,
		mailListTemplate:   maillist,
		detailsTemplate:    details,
		errorTemplate:      errorTmpl,
		loginTemplate:      login,
		statusLineTemplate: statusLine,
		foldersTemplate:    folders,
		mailNewTemplate:    mailNew,
		mailTemplate:       mailTmpl,
		signupTemplate:     signup,
		registerTemplate:   register,
		settingsTemplate:   settings,
	}, nil
}

func parseTemplate(path, staticDir string) (*template.Template, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("unable to read template %s: %w", path, err)
	}
	// The head and the foot of all pages.
	commonPath := filepath.Join(filepath.Dir(path), CommonTemplateName)
	shared, err := os.ReadFile(commonPath)
	if err != nil {
		return nil, fmt.Errorf("unable to read template %s: %w", commonPath, err)
	}
	content = append(content, shared...)

	content = staticAddress.ReplaceAllFunc(content, func(quoted []byte) []byte {
		address := string(bytes.Trim(quoted, `"`))
		file, err := os.ReadFile(filepath.Join(staticDir, address))
		if err != nil {
			return quoted
		}
		return fmt.Appendf(nil, `"%s?v=%.6x"`, address, sha256.Sum256(file))
	})
	return template.New(filepath.Base(path)).Funcs(templateFuncs).Parse(string(content))
}

var templateFuncs = template.FuncMap{"sender": senderName, "initial": initial}

// senderName returns the name without the address, if there is one.
func senderName(from string) string {
	if address, err := mail.ParseAddress(from); err == nil && strings.TrimSpace(address.Name) != "" {
		return address.Name
	}
	return from
}

// initial is the letter that stands for a user.
func initial(name string) string {
	for _, letter := range name {
		return strings.ToUpper(string(letter))
	}
	return ""
}

func (t *Templater) ExecuteIndex(data any) string {
	return executeTemplateCommon(t.indexTemplate, data)
}

func (t *Templater) ExecuteMailList(data any) string {
	return executeTemplateCommon(t.mailListTemplate, data)
}

func (t *Templater) ExecuteDetails(data any) string {
	return executeTemplateCommon(t.detailsTemplate, data)
}

func (t *Templater) ExecuteError(data any) string {
	return executeTemplateCommon(t.errorTemplate, data)
}

func (t *Templater) ExecuteLogin(data any) string {
	return executeTemplateCommon(t.loginTemplate, data)
}

func (t *Templater) ExecuteSignup(data any) string {
	return executeTemplateCommon(t.signupTemplate, data)
}

func (t *Templater) ExecuteRegister(data any) string {
	return executeTemplateCommon(t.registerTemplate, data)
}

func (t *Templater) ExecuteStatusLine(data any) string {
	return executeTemplateCommon(t.statusLineTemplate, data)
}

func (t *Templater) ExecuteFolders(data any) string {
	return executeTemplateCommon(t.foldersTemplate, data)
}

func (t *Templater) ExecuteNewMail(data any) string {
	return executeTemplateCommon(t.mailNewTemplate, data)
}

// ExecuteMail returns the complete message.
func (t *Templater) ExecuteMail(m outgoingMail) (string, error) {
	header, err := m.header()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if err := t.mailTemplate.Execute(&out, header); err != nil {
		return "", err
	}
	message := strings.ReplaceAll(out.String(), "\r\n", "\n")
	return strings.ReplaceAll(message, "\n", "\r\n"), nil
}

func (t *Templater) ExecuteSettings(data any) string {
	return executeTemplateCommon(t.settingsTemplate, data)
}

func executeTemplateCommon(t *template.Template, values any) string {
	buffer := &bytes.Buffer{}
	if err := t.Execute(buffer, values); err != nil {
		log.Printf("Could not execute template: %s", err)
	}
	return buffer.String()
}
