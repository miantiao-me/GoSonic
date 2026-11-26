// Package i18n manages the host language exposed to plugins via host.language()
// and locales/<lang>.json lookup, matching MyGo Music's i18n contract.
package i18n

import (
	"strings"
	"sync/atomic"
)

const (
	English = "en"
	Chinese = "zh-CN"
)

// Languages lists the locale codes MyGo Music plugins provide translations for.
var Languages = []struct{ Code, Name string }{
	{English, "English"},
	{Chinese, "简体中文"},
}

var language atomic.Pointer[string]

// SetLanguage sets the active language for plugins ("en" or "zh-CN").
func SetLanguage(code string) {
	norm := English
	c := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), "_", "-"))
	if c == "zh" || strings.HasPrefix(c, "zh-") {
		norm = Chinese
	}
	language.Store(&norm)
}

// Language returns the active plugin language ("en" or "zh-CN").
func Language() string {
	if l := language.Load(); l != nil {
		return *l
	}
	return English
}
