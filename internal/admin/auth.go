package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookie = "admin_session"
	stateCookie   = "admin_oauth_state"
	sessionTTL    = 12 * time.Hour
	devActor      = "dev(local)"
)

// Auth는 GitHub OAuth 로그인과 서명된 세션 쿠키다. DevNoAuth면 로그인 없이 통과한다(APP_ENV=local 전용).
type Auth struct {
	DevNoAuth    bool
	ClientID     string
	ClientSecret string
	Allow        []string // 허용 GitHub 로그인(소문자)
	Key          []byte   // 세션 서명 키
	BaseURL      string   // 공개 주소. 콜백 = BaseURL + /admin/auth/callback
	GitHubURL    string   // 기본 https://github.com (테스트에서 바꾼다)
	GitHubAPI    string   // 기본 https://api.github.com
	HTTP         *http.Client
}

// AuthFromEnv는 환경 변수로 Auth를 만든다. 관리 페이지 설정이 없으면 nil(관리 페이지 끔).
// ADMIN_DEV_NOAUTH=1은 APP_ENV=local일 때만 허용하고, 그 밖에서 켜려 하면 오류(시작 실패)다.
func AuthFromEnv(getenv func(string) string) (*Auth, error) {
	switch getenv("ADMIN_DEV_NOAUTH") {
	case "", "0":
	case "1":
		if getenv("APP_ENV") != "local" {
			return nil, errors.New("ADMIN_DEV_NOAUTH=1은 APP_ENV=local에서만 쓸 수 있습니다")
		}
		return &Auth{DevNoAuth: true}, nil
	default:
		return nil, errors.New("ADMIN_DEV_NOAUTH는 0 또는 1")
	}
	if getenv("GITHUB_CLIENT_ID") == "" {
		return nil, nil
	}
	a := &Auth{
		ClientID: getenv("GITHUB_CLIENT_ID"), ClientSecret: getenv("GITHUB_CLIENT_SECRET"),
		Key: []byte(getenv("ADMIN_SESSION_KEY")), BaseURL: strings.TrimRight(getenv("ADMIN_BASE_URL"), "/"),
		GitHubURL: "https://github.com", GitHubAPI: "https://api.github.com",
		HTTP: &http.Client{Timeout: 10 * time.Second},
	}
	for _, l := range strings.Split(getenv("ADMIN_GITHUB_ALLOW"), ",") {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
			a.Allow = append(a.Allow, l)
		}
	}
	switch {
	case a.ClientSecret == "":
		return nil, errors.New("GITHUB_CLIENT_SECRET가 필요합니다")
	case len(a.Key) < 32:
		return nil, errors.New("ADMIN_SESSION_KEY는 32자 이상이어야 합니다")
	case len(a.Allow) == 0:
		return nil, errors.New("ADMIN_GITHUB_ALLOW가 필요합니다")
	case a.BaseURL == "":
		return nil, errors.New("ADMIN_BASE_URL이 필요합니다(예: http://localhost:8080)")
	}
	return a, nil
}

func (a *Auth) secure() bool { return strings.HasPrefix(a.BaseURL, "https://") }

func (a *Auth) sign(payload string) string {
	m := hmac.New(sha256.New, a.Key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *Auth) newSession(login string, now time.Time) string {
	p := login + "|" + strconv.FormatInt(now.Add(sessionTTL).Unix(), 10)
	return base64.RawURLEncoding.EncodeToString([]byte(p)) + "." + a.sign(p)
}

// actor는 요청의 운영자 로그인이다. 로그인하지 않았으면 "".
func (a *Auth) actor(r *http.Request) string {
	if a.DevNoAuth {
		return devActor
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	enc, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !hmac.Equal([]byte(sig), []byte(a.sign(string(raw)))) {
		return ""
	}
	login, exp, _ := strings.Cut(string(raw), "|")
	if e, err := strconv.ParseInt(exp, 10, 64); err != nil || time.Now().Unix() > e || !slices.Contains(a.Allow, login) {
		return "" // 만료됐거나 허용 목록에서 빠진 계정
	}
	return login
}

func (a *Auth) cookie(name, value, path string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: a.secure(), SameSite: http.SameSiteLaxMode}
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	if a.DevNoAuth {
		http.Redirect(w, r, "/admin/", http.StatusFound)
		return
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	state := hex.EncodeToString(b)
	http.SetCookie(w, a.cookie(stateCookie, state, "/admin/auth/", 600))
	q := url.Values{"client_id": {a.ClientID}, "redirect_uri": {a.BaseURL + "/admin/auth/callback"},
		"state": {state}, "scope": {""}, "allow_signup": {"false"}}
	http.Redirect(w, r, a.GitHubURL+"/login/oauth/authorize?"+q.Encode(), http.StatusFound)
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(stateCookie)
	if err != nil || c.Value == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "로그인 상태가 맞지 않습니다. 다시 로그인하세요.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, a.cookie(stateCookie, "", "/admin/auth/", -1))
	login, err := a.githubLogin(r, r.URL.Query().Get("code"))
	if err != nil {
		slog.Warn("admin: github login failed", "err", err)
		http.Error(w, "GitHub 로그인에 실패했습니다.", http.StatusBadGateway)
		return
	}
	if !slices.Contains(a.Allow, strings.ToLower(login)) {
		slog.Warn("admin: login denied", "login", login)
		http.Error(w, "허용되지 않은 계정입니다.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, a.cookie(sessionCookie, a.newSession(strings.ToLower(login), time.Now()), "/admin/", int(sessionTTL.Seconds())))
	slog.Info("admin: login", "login", login)
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, a.cookie(sessionCookie, "", "/admin/", -1))
	w.WriteHeader(http.StatusNoContent)
}

// githubLogin은 code를 access token으로 바꾸고 그 토큰의 GitHub 로그인을 돌려준다. 토큰은 저장하지 않는다.
func (a *Auth) githubLogin(r *http.Request, code string) (string, error) {
	form := url.Values{"client_id": {a.ClientID}, "client_secret": {a.ClientSecret}, "code": {code},
		"redirect_uri": {a.BaseURL + "/admin/auth/callback"}}
	req, _ := http.NewRequestWithContext(r.Context(), "POST", a.GitHubURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := a.doJSON(req, &tok); err != nil {
		return "", err
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("token exchange: %s", tok.Error)
	}
	req, _ = http.NewRequestWithContext(r.Context(), "GET", a.GitHubAPI+"/user", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	var user struct {
		Login string `json:"login"`
	}
	if err := a.doJSON(req, &user); err != nil {
		return "", err
	}
	if user.Login == "" {
		return "", errors.New("github user: empty login")
	}
	return user.Login, nil
}

func (a *Auth) doJSON(req *http.Request, out any) error {
	resp, err := a.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return ue.Err // 주소·본문을 로그에 남기지 않는다
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %d", req.Method, req.URL.Path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
