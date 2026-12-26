package live

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestWebAuthInlineLoginPersistenceAndNoBasicPopup(t *testing.T) {
	stateDir := t.TempDir()
	auth, err := NewWebAuth(stateDir, "operator", "strong-pass", "CoreSatellite", "测试控制台")
	if err != nil {
		t.Fatal(err)
	}
	protected := auth.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusNoContent)
		case "/":
			_, _ = w.Write([]byte("DASHBOARD_OK"))
		case "/api/data":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	srv := httptest.NewServer(protected)
	defer srv.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	// 1. /healthz 无需登录
	res, err := client.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for /healthz, got %d", res.StatusCode)
	}

	// 2. 未登录访问首页：返回内嵌登录页，且绝不能包含 WWW-Authenticate 弹窗头
	res, err = client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 inline login page, got %d", res.StatusCode)
	}
	if got := res.Header.Get("WWW-Authenticate"); got != "" {
		t.Fatalf("must not send WWW-Authenticate popup header, got %q", got)
	}
	if !strings.Contains(string(body), `id="login-form"`) {
		t.Fatalf("expected inline login form, got %s", string(body))
	}

	// 3. 未登录访问 API：返回 401 JSON，且无 WWW-Authenticate 头
	res, err = client.Get(srv.URL + "/api/data")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated API, got %d", res.StatusCode)
	}
	if got := res.Header.Get("WWW-Authenticate"); got != "" {
		t.Fatalf("must not send WWW-Authenticate on 401 API, got %q", got)
	}

	// 4. 跨源登录请求应被拦截
	crossReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/login", strings.NewReader(`{"username":"operator","password":"strong-pass"}`))
	crossReq.Header.Set("Origin", "https://evil.example")
	crossReq.Header.Set("Content-Type", "application/json")
	res, err = client.Do(crossReq)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin login, got %d", res.StatusCode)
	}

	// 5. 错误密码返回 401 且无弹窗头
	badPayload, _ := json.Marshal(map[string]string{"username": "operator", "password": "wrong"})
	res, err = client.Post(srv.URL+"/api/login", "application/json", bytes.NewReader(badPayload))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected wrong password response: status=%d header=%q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}

	// 6. 正确账号密码登录，获得持久化 Cookie，后续请求免输直达控制台
	okPayload, _ := json.Marshal(map[string]string{"username": "operator", "password": "strong-pass"})
	res, err = client.Post(srv.URL+"/api/login", "application/json", bytes.NewReader(okPayload))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 login success, got %d", res.StatusCode)
	}
	u, _ := url.Parse(srv.URL)
	cookies := jar.Cookies(u)
	if len(cookies) != 1 {
		t.Fatalf("expected 1 session cookie, got %d", len(cookies))
	}

	res, err = client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "DASHBOARD_OK" {
		t.Fatalf("expected dashboard after login, got %q", string(body))
	}

	// 7. 模拟容器/进程重启（复用同一 stateDir），手机已保存的 Cookie 依然有效
	restartedAuth, err := NewWebAuth(stateDir, "operator", "strong-pass", "CoreSatellite", "测试控制台")
	if err != nil {
		t.Fatal(err)
	}
	reqAfterRestart := httptest.NewRequest(http.MethodGet, "http://example.local/api/data", nil)
	reqAfterRestart.AddCookie(cookies[0])
	if ok, _ := restartedAuth.Authenticated(reqAfterRestart); !ok {
		t.Fatal("expected session cookie to remain valid across service restart")
	}

	// 8. 修改管理密码后，旧 Cookie 立即失效
	changedPwdAuth, err := NewWebAuth(stateDir, "operator", "new-pass", "CoreSatellite", "测试控制台")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := changedPwdAuth.Authenticated(reqAfterRestart); ok {
		t.Fatal("expected old cookie to be invalidated when password changes")
	}

	// 9. 同域名下不同实例拥有独立 Cookie 名称，互不覆盖
	otherInstanceAuth, err := NewWebAuth(t.TempDir(), "operator", "strong-pass", "CoreSatellite", "实例B")
	if err != nil {
		t.Fatal(err)
	}
	if otherInstanceAuth.cookieName == auth.cookieName {
		t.Fatalf("expected distinct cookie names across instances, both got %q", auth.cookieName)
	}

	// 10. 滑动续期与过期校验
	auth.now = func() time.Time { return time.Now().Add(15 * 24 * time.Hour) }
	if ok, renew := auth.Authenticated(reqAfterRestart); !ok || !renew {
		t.Fatalf("expected valid session requiring sliding renewal after 15d, got ok=%v renew=%v", ok, renew)
	}
	auth.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	if ok, _ := auth.Authenticated(reqAfterRestart); ok {
		t.Fatal("expected expired cookie after 31d to be rejected")
	}
	auth.now = time.Now

	// 11. 退出登录后 Cookie 被清理，恢复为登录页
	res, err = client.Post(srv.URL+"/api/logout", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res, err = client.Get(srv.URL + "/api/data")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", res.StatusCode)
	}
}
