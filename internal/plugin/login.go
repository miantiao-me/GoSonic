package plugin

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rsc.io/qr"

	"gosonic/internal/music"
)

// LoginPhase models the explicit state machine of a headless plugin sign-in flow:
//
//	idle -> starting -> {qr | oauth | awaiting_cookie} -> verifying -> succeeded | failed | canceled
type LoginPhase string

const (
	PhaseIdle           LoginPhase = "idle"
	PhaseStarting       LoginPhase = "starting"
	PhaseQR             LoginPhase = "qr"
	PhaseOAuth          LoginPhase = "oauth"
	PhaseAwaitingCookie LoginPhase = "awaiting_cookie"
	PhaseVerifying      LoginPhase = "verifying"
	PhaseSucceeded      LoginPhase = "succeeded"
	PhaseFailed         LoginPhase = "failed"
	PhaseCanceled       LoginPhase = "canceled"
)

// IsActive reports whether the sign-in flow is still in progress and should be polled.
func (p LoginPhase) IsActive() bool {
	switch p {
	case PhaseStarting, PhaseQR, PhaseOAuth, PhaseAwaitingCookie, PhaseVerifying:
		return true
	default:
		return false
	}
}

// LoginStatus is the JSON-friendly snapshot of a plugin's sign-in state machine.
type LoginStatus struct {
	Phase      LoginPhase     `json:"phase"`
	Active     bool           `json:"active"`
	PromptText string         `json:"promptText,omitempty"`
	HasQR      bool           `json:"hasQr,omitempty"`
	QRText     string         `json:"qrText,omitempty"`
	OpenURL    string         `json:"openUrl,omitempty"`
	WebSignIn  *WebSignIn     `json:"webSignIn,omitempty"`
	Account    *music.Account `json:"account,omitempty"`
	Error      string         `json:"error,omitempty"`
	UpdatedAt  time.Time      `json:"updatedAt,omitempty"`
}

var loginGen atomic.Uint64

type loginSession struct {
	gen      uint64
	mu       sync.Mutex
	status   LoginStatus
	cookieCh chan string
	cancelCh chan struct{}
	terminal bool
}

func newLoginSession() *loginSession {
	return &loginSession{
		gen: loginGen.Add(1),
		status: LoginStatus{
			Phase:      PhaseStarting,
			Active:     true,
			PromptText: "Starting sign-in flow...",
			UpdatedAt:  time.Now(),
		},
		cookieCh: make(chan string, 1),
		cancelCh: make(chan struct{}),
	}
}

func (s *loginSession) snapshot() LoginStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *loginSession) update(fn func(*LoginStatus)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal {
		return false
	}
	fn(&s.status)
	s.status.Active = s.status.Phase.IsActive()
	s.status.UpdatedAt = time.Now()
	if !s.status.Active {
		s.terminal = true
	}
	return true
}

func (s *loginSession) cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal {
		return
	}
	s.terminal = true
	s.status.Phase = PhaseCanceled
	s.status.Active = false
	s.status.UpdatedAt = time.Now()
	close(s.cancelCh)
}

// StartSignIn begins an asynchronous sign-in session for plugin id, bridging
// host.signInPrompt, host.openURL, and host.webSignIn into explicit LoginPhase states.
func (m *Manager) StartSignIn(id string) (LoginStatus, error) {
	mp, err := m.mustGet(id)
	if err != nil {
		return LoginStatus{}, err
	}
	if !mp.Plugin.Can("signIn") {
		return LoginStatus{}, music.ErrUnsupported
	}

	m.CancelSignIn(id)

	sess := newLoginSession()
	m.mu.Lock()
	m.logins[id] = sess
	m.mu.Unlock()

	isCurrent := func() bool {
		m.mu.RLock()
		cur := m.logins[id]
		m.mu.RUnlock()
		return cur != nil && cur.gen == sess.gen
	}

	p := mp.Plugin
	p.OnSignInPrompt(func(prompt music.SignInPrompt) {
		if !isCurrent() {
			return
		}
		sess.update(func(st *LoginStatus) {
			st.PromptText = prompt.Text
			if prompt.QR != "" {
				st.Phase = PhaseQR
				st.QRText = prompt.QR
				st.HasQR = true
			}
		})
	})
	p.OnOpenURL(func(u string) error {
		if !isCurrent() {
			return errors.New("sign-in canceled")
		}
		if !sess.update(func(st *LoginStatus) {
			st.Phase = PhaseOAuth
			st.OpenURL = u
			if st.PromptText == "" || st.PromptText == "Starting sign-in flow..." {
				st.PromptText = "Open the link in a new tab to complete sign-in."
			}
		}) {
			return errors.New("sign-in canceled")
		}
		return nil
	})
	p.OnWebSignIn(func(req WebSignIn) (string, error) {
		if !isCurrent() {
			return "", errors.New("sign-in canceled")
		}
		reqCopy := req
		if !sess.update(func(st *LoginStatus) {
			st.Phase = PhaseAwaitingCookie
			st.WebSignIn = &reqCopy
			st.PromptText = "Sign in on the target site in your browser and paste the Cookie header below."
		}) {
			return "", errors.New("sign-in canceled")
		}

		timer := time.NewTimer(signInTimeout)
		defer timer.Stop()
		select {
		case cookie := <-sess.cookieCh:
			sess.update(func(st *LoginStatus) {
				st.Phase = PhaseVerifying
				st.PromptText = "Verifying cookie..."
			})
			return cookie, nil
		case <-sess.cancelCh:
			return "", errors.New("sign-in canceled")
		case <-timer.C:
			return "", errors.New("timed out waiting for cookie")
		}
	})

	go func() {
		acct, signInErr := p.SignIn()
		if !isCurrent() {
			return
		}
		sess.update(func(st *LoginStatus) {
			if signInErr != nil {
				st.Phase = PhaseFailed
				st.Error = signInErr.Error()
				return
			}
			st.Phase = PhaseSucceeded
			st.Account = acct
			st.PromptText = "Signed in"
			st.WebSignIn = nil
			st.HasQR = false
			st.QRText = ""
		})
	}()

	return sess.snapshot(), nil
}

// LoginStatus returns the current sign-in snapshot for plugin id.
func (m *Manager) LoginStatus(id string) LoginStatus {
	m.mu.RLock()
	sess := m.logins[id]
	m.mu.RUnlock()
	if sess == nil {
		return LoginStatus{Phase: PhaseIdle}
	}
	return sess.snapshot()
}

// SubmitWebSignInCookie supplies a browser cookie header to a plugin in PhaseAwaitingCookie.
func (m *Manager) SubmitWebSignInCookie(id, rawCookie string) error {
	m.mu.RLock()
	sess := m.logins[id]
	m.mu.RUnlock()
	if sess == nil {
		return errors.New("no active sign-in session")
	}
	cookie := normalizeCookieHeader(rawCookie)
	if cookie == "" {
		return errors.New("cookie cannot be empty")
	}

	st := sess.snapshot()
	if st.Phase != PhaseAwaitingCookie || st.WebSignIn == nil {
		return errors.New("plugin is not waiting for a cookie")
	}
	if missing := missingCookieNames(cookie, st.WebSignIn.Until); len(missing) > 0 {
		return fmt.Errorf("cookie is missing required fields: %s", strings.Join(missing, ", "))
	}
	select {
	case sess.cookieCh <- cookie:
		return nil
	default:
		return errors.New("cookie already submitted and awaiting verification")
	}
}

// CancelSignIn cancels an in-progress sign-in session if any.
func (m *Manager) CancelSignIn(id string) {
	m.mu.Lock()
	sess := m.logins[id]
	delete(m.logins, id)
	m.mu.Unlock()
	if sess != nil {
		sess.cancel()
	}
}

// SignOut signs out from plugin id and resets any active login session.
func (m *Manager) SignOut(id string) error {
	m.CancelSignIn(id)
	mp, err := m.mustGet(id)
	if err != nil {
		return err
	}
	return mp.Plugin.SignOut()
}

// LoginQRPNG renders the active sign-in QR code as a PNG using rsc.io/qr.
func (m *Manager) LoginQRPNG(id string) ([]byte, error) {
	st := m.LoginStatus(id)
	if !st.HasQR || st.QRText == "" {
		return nil, os.ErrNotExist
	}
	return QRCodePNG(st.QRText)
}

// QRCodePNG encodes text directly via rsc.io/qr's native PNG encoder.
func QRCodePNG(text string) ([]byte, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	return code.PNG(), nil
}

func normalizeCookieHeader(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 7 && strings.EqualFold(s[:7], "cookie:") {
		s = strings.TrimSpace(s[7:])
	}
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "; ")
	return strings.TrimSpace(s)
}

func missingCookieNames(cookie string, required []string) []string {
	present := map[string]bool{}
	for _, part := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k != "" && strings.TrimSpace(v) != "" {
			present[k] = true
		}
	}
	var missing []string
	for _, name := range required {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	return missing
}
