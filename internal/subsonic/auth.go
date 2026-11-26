package subsonic

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"gosonic/internal/config"
	"gosonic/internal/music"
)

var safeCallbackRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$.]*$`)

// apiError maps directly to a Subsonic <error code="..." message="..."/> response.
type apiError struct {
	code    int
	message string
}

func (e *apiError) Error() string { return e.message }

func errMissing(name string) error {
	return &apiError{code: ErrMissingParam, message: "Required parameter '" + name + "' is missing"}
}

func errNotFound(msg string) error { return &apiError{code: ErrDataNotFound, message: msg} }
func errForbidden(msg string) error { return &apiError{code: ErrNotAuthorized, message: msg} }
func errGeneric(msg string) error   { return &apiError{code: ErrGeneric, message: msg} }

func errorToSubsonic(err error) Subsonic {
	var ae *apiError
	if errors.As(err, &ae) {
		return errResponse(ae.code, ae.message)
	}
	switch {
	case errors.Is(err, music.ErrSignIn):
		return errResponse(ErrNotAuthorized, err.Error())
	case errors.Is(err, music.ErrUnavailable):
		return errResponse(ErrDataNotFound, err.Error())
	default:
		return errResponse(ErrGeneric, err.Error())
	}
}

func (s *Server) authenticate(r *http.Request) (config.User, error) {
	u := strings.TrimSpace(param(r, "u"))
	p := param(r, "p")
	t := strings.TrimSpace(param(r, "t"))
	salt := param(r, "s")

	if u == "" {
		if bu, bp, ok := r.BasicAuth(); ok {
			u, p = bu, bp
		}
	}
	if u == "" {
		return config.User{}, errMissing("u")
	}

	user, found := s.cfg.FindUser(u)
	if !found {
		return config.User{}, &apiError{code: ErrWrongAuth, message: "Wrong username or password"}
	}

	if t != "" && salt != "" {
		sum := md5.Sum([]byte(user.Password + salt))
		expected := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(t)), []byte(expected)) == 1 {
			return user, nil
		}
		return config.User{}, &apiError{code: ErrWrongAuth, message: "Wrong username or password"}
	}

	if p != "" {
		plain := p
		if strings.HasPrefix(p, "enc:") {
			decoded, err := hex.DecodeString(strings.TrimPrefix(p, "enc:"))
			if err != nil {
				return config.User{}, &apiError{code: ErrWrongAuth, message: "Wrong username or password"}
			}
			plain = string(decoded)
		}
		if subtle.ConstantTimeCompare([]byte(plain), []byte(user.Password)) == 1 {
			return user, nil
		}
	}

	return config.User{}, &apiError{code: ErrWrongAuth, message: "Wrong username or password"}
}

func writeResponse(w http.ResponseWriter, r *http.Request, resp Subsonic) {
	format := strings.ToLower(strings.TrimSpace(param(r, "f")))
	if format == "" {
		format = strings.ToLower(strings.TrimSpace(param(r, "format")))
	}

	switch format {
	case "json":
		b, err := json.Marshal(JSONWrapper{Subsonic: resp})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(b)
	case "jsonp":
		cb := strings.TrimSpace(param(r, "callback"))
		if !safeCallbackRe.MatchString(cb) {
			cb = "callback"
		}
		b, err := json.Marshal(JSONWrapper{Subsonic: resp})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte(cb + "("))
		_, _ = w.Write(b)
		_, _ = w.Write([]byte(");"))
	default:
		b, err := xml.MarshalIndent(resp, "", "  ")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write([]byte(xml.Header))
		_, _ = w.Write(b)
	}
}

func param(r *http.Request, key string) string {
	if r.Form != nil {
		if v := r.Form.Get(key); v != "" {
			return v
		}
	}
	return r.URL.Query().Get(key)
}

func params(r *http.Request, key string) []string {
	if r.Form != nil {
		if vs := r.Form[key]; len(vs) > 0 {
			return vs
		}
	}
	return r.URL.Query()[key]
}

func requireParam(r *http.Request, key string) (string, error) {
	v := strings.TrimSpace(param(r, key))
	if v == "" {
		return "", errMissing(key)
	}
	return v, nil
}

func paramInt(r *http.Request, key string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(param(r, key)))
	if err != nil {
		return def
	}
	return n
}

func paramBool(r *http.Request, key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(param(r, key))) {
	case "":
		return def
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}
