// Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24.
package plugin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/webapi"

	"gosonic/internal/i18n"
	"gosonic/internal/music"
)

// WebSignIn describes a host.webSignIn request from a plugin.
type WebSignIn struct {
	Plugin    string   `json:"-"`
	Name      string   `json:"-"`
	URL       string   `json:"url"`
	CookiesOf string   `json:"cookiesOf"`
	Until     []string `json:"until"`
	UserAgent string   `json:"userAgent,omitempty"`
}

type native = func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error)

func (p *Plugin) installHost(v *vm) error {
	rt := v.rt
	logFn := func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = a.String()
		}
		slog.Info("plugin console", "plugin", p.manifest.ID, "msg", strings.Join(parts, " "))
		return moejs.Undefined(), nil
	}
	if err := rt.SetGlobal("console", map[string]any{
		"log":   moejs.NativeFunc(logFn),
		"info":  moejs.NativeFunc(logFn),
		"warn":  moejs.NativeFunc(logFn),
		"error": moejs.NativeFunc(logFn),
	}); err != nil {
		return err
	}
	return rt.SetGlobal("host", map[string]any{
		"platform": runtime.GOOS,
		"arch":     runtime.GOARCH,
		"dir":      p.dir,
		"dataDir":  p.data,
		"storage": map[string]any{
			"get":    moejs.NativeFunc(p.storageGet(v)),
			"set":    moejs.NativeFunc(p.storageSet(v)),
			"remove": moejs.NativeFunc(p.storageRemove),
		},
		"language": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			return moejs.String(i18n.Language()), nil
		}),
		"t": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return moejs.String(p.t(moejs.Arg(args, 0).String())), nil
		}),
		"setting": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return moejs.String(p.Setting(moejs.Arg(args, 0).String())), nil
		}),
		"openURL": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			address := moejs.Arg(args, 0).String()
			if u, err := url.Parse(address); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
				return moejs.Undefined(), fmt.Errorf("not a web address: %s", address)
			}
			p.mu.Lock()
			fn := p.onOpenURL
			p.mu.Unlock()
			if fn == nil {
				return moejs.Undefined(), errors.New("can't open pages here")
			}
			return moejs.Undefined(), fn(address)
		}),
		"signInPrompt": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			var prompt music.SignInPrompt
			if err := v.rt.ToGoInto(moejs.Arg(args, 0), &prompt); err != nil {
				return moejs.Undefined(), err
			}
			p.mu.Lock()
			show := p.prompt
			p.mu.Unlock()
			if show != nil {
				show(prompt)
			}
			return moejs.Undefined(), nil
		}),
		"crypto": map[string]any{
			"md5": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
				sum := md5.Sum([]byte(moejs.Arg(args, 0).String()))
				return moejs.String(hex.EncodeToString(sum[:])), nil
			}),
			"aesEcbEncrypt": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
				out, err := aesECB([]byte(moejs.Arg(args, 0).String()), []byte(moejs.Arg(args, 1).String()))
				if err != nil {
					return moejs.Undefined(), err
				}
				return moejs.String(hex.EncodeToString(out)), nil
			}),
		},
		"removeDataDir": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			name := moejs.Arg(args, 0).String()
			if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
				return moejs.Undefined(), fmt.Errorf("not a folder of the plugin's data: %s", name)
			}
			return moejs.Undefined(), os.RemoveAll(filepath.Join(p.data, name))
		}),
		"waitForRedirect": moejs.NativeFunc(p.waitForRedirect(v)),
		"webSignIn":       moejs.NativeFunc(p.webSignIn(v)),
		"spawn":           moejs.NativeFunc(p.spawn(v)),
	})
}

func (p *Plugin) storageGet(v *vm) native {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		p.mu.Lock()
		raw, ok := p.storage[moejs.Arg(args, 0).String()]
		p.mu.Unlock()
		if !ok {
			return moejs.Undefined(), nil
		}
		return v.rt.ParseJSON(raw)
	}
}

func (p *Plugin) storageSet(v *vm) native {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		raw, err := v.rt.AppendJSON(nil, moejs.Arg(args, 1))
		if err != nil {
			return moejs.Undefined(), err
		}
		p.mu.Lock()
		p.storage[moejs.Arg(args, 0).String()] = raw
		err = p.writeJSON("storage.json", p.storage)
		p.mu.Unlock()
		return moejs.Undefined(), err
	}
}

func (p *Plugin) storageRemove(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.storage, moejs.Arg(args, 0).String())
	return moejs.Undefined(), p.writeJSON("storage.json", p.storage)
}

func (p *Plugin) waitForRedirect(v *vm) native {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		if len(p.manifest.Permissions.Network) == 0 {
			return moejs.Undefined(), errors.New("waitForRedirect needs the network permission")
		}
		var o struct {
			Port    int    `json:"port"`
			Path    string `json:"path"`
			Timeout int64  `json:"timeout"`
			Page    string `json:"page"`
		}
		if err := v.rt.ToGoInto(moejs.Arg(args, 0), &o); err != nil {
			return moejs.Undefined(), err
		}
		if o.Page == "" {
			o.Page = "You're signed in. You can close this page."
		}
		wait := time.Duration(o.Timeout) * time.Millisecond
		if wait <= 0 {
			wait = signInTimeout
		}
		promise, settle := v.loop.NewPromise()
		go func() {
			query, err := awaitRedirect(o.Port, o.Path, o.Page, wait)
			settle(func(rt *moejs.Runtime) (moejs.Value, error) {
				if err != nil {
					return moejs.Undefined(), err
				}
				return rt.FromGo(query)
			})
		}()
		return promise, nil
	}
}

func awaitRedirect(port int, path, page string, wait time.Duration) (map[string]any, error) {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	got := make(chan map[string]any, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path != "" && r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		query := map[string]any{}
		for k, vs := range r.URL.Query() {
			query[k] = vs[0]
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, page)
		select {
		case got <- query:
		default:
		}
	})}
	go srv.Serve(l)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	select {
	case q := <-got:
		return q, nil
	case <-time.After(wait):
		return nil, errors.New("timed out waiting for sign-in redirect")
	}
}

func (p *Plugin) webSignIn(v *vm) native {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		var o WebSignIn
		if err := v.rt.ToGoInto(moejs.Arg(args, 0), &o); err != nil {
			return moejs.Undefined(), err
		}
		if err := p.checkWebSignIn(o); err != nil {
			return moejs.Undefined(), err
		}
		o.Plugin, o.Name = p.manifest.ID, p.manifest.Name
		p.mu.Lock()
		handler := p.onWebSignIn
		p.mu.Unlock()
		if handler == nil {
			return moejs.Undefined(), errors.New("webSignIn is only available during interactive sign-in")
		}
		promise, settle := v.loop.NewPromise()
		go func() {
			cookie, err := handler(o)
			settle(func(rt *moejs.Runtime) (moejs.Value, error) {
				if err != nil {
					return moejs.Undefined(), err
				}
				return rt.FromGo(map[string]any{"cookie": cookie})
			})
		}()
		return promise, nil
	}
}

func (p *Plugin) checkWebSignIn(o WebSignIn) error {
	network := p.manifest.Permissions.Network
	if len(network) == 0 {
		return errors.New("webSignIn needs the network permission")
	}
	if u, err := url.Parse(o.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("not a secure web address to sign in on: %s", o.URL)
	}
	u, err := url.Parse(o.CookiesOf)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("cookiesOf isn't a secure web address: %s", o.CookiesOf)
	}
	if err := webapi.AllowHosts(network...)(&http.Request{URL: u}); err != nil {
		return fmt.Errorf("the plugin can't reach %s, so it can't have its cookies", u.Hostname())
	}
	if len(o.Until) == 0 {
		return errors.New("webSignIn needs the names of the cookies that say it's done, as until")
	}
	return nil
}

func aesECB(key, text []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(text)%aes.BlockSize
	text = append(append([]byte(nil), text...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(text))
	for i := 0; i < len(text); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], text[i:i+aes.BlockSize])
	}
	return out, nil
}
