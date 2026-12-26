package live

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	sessionTTL        = 30 * 24 * time.Hour
	sessionRenewAfter = 10 * 24 * time.Hour
	authKeyFile       = "auth.key"
)

// WebAuth 提供内嵌网页表单登录与 HMAC 签名 Cookie 会话，避免浏览器弹出原生 Basic Auth 弹窗。
type WebAuth struct {
	userHash     [32]byte
	passwordHash [32]byte
	hmacKey      [32]byte
	cookieName   string
	title        string
	subtitle     string
	now          func() time.Time
}

// NewWebAuth 创建网页认证实例。若提供 stateDir，会将随机签名密钥持久化至 stateDir/auth.key，
// 使服务或容器重启后手机端登录态依然保持有效；账号或密码变更后旧会话自动失效。
func NewWebAuth(stateDir, user, password, title, subtitle string) (*WebAuth, error) {
	secret, err := loadOrCreateSecret(stateDir)
	if err != nil {
		return nil, err
	}
	uh := sha256.Sum256([]byte(user))
	ph := sha256.Sum256([]byte(password))
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("CoreSatellite-WebAuth-v1:"))
	_, _ = mac.Write(uh[:])
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write(ph[:])
	var key [32]byte
	copy(key[:], mac.Sum(nil))
	return &WebAuth{
		userHash:     uh,
		passwordHash: ph,
		hmacKey:      key,
		cookieName:   "cs_auth_" + hex.EncodeToString(key[:6]),
		title:        title,
		subtitle:     subtitle,
		now:          time.Now,
	}, nil
}

func loadOrCreateSecret(stateDir string) ([]byte, error) {
	if stateDir == "" {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		return secret, nil
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(stateDir, authKeyFile)
	if raw, err := os.ReadFile(keyPath); err == nil {
		if decoded, decErr := hex.DecodeString(strings.TrimSpace(string(raw))); decErr == nil && len(decoded) >= 32 {
			return decoded[:32], nil
		}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	encoded := []byte(hex.EncodeToString(secret) + "\n")
	tmp := keyPath + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, keyPath); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return secret, nil
}

func (a *WebAuth) checkCredentials(user, password string) bool {
	uh := sha256.Sum256([]byte(user))
	ph := sha256.Sum256([]byte(password))
	uOK := subtle.ConstantTimeCompare(uh[:], a.userHash[:])
	pOK := subtle.ConstantTimeCompare(ph[:], a.passwordHash[:])
	return uOK&pOK == 1
}

func (a *WebAuth) signToken(expiresAt int64) string {
	expStr := strconv.FormatInt(expiresAt, 10)
	sig := a.computeMAC(expStr)
	return expStr + "." + hex.EncodeToString(sig)
}

func (a *WebAuth) computeMAC(payload string) []byte {
	mac := hmac.New(sha256.New, a.hmacKey[:])
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (a *WebAuth) verifyToken(token string) (expiresAt int64, ok bool) {
	expStr, sigHex, found := strings.Cut(token, ".")
	if !found || expStr == "" || sigHex == "" {
		return 0, false
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return 0, false
	}
	expected := a.computeMAC(expStr)
	if !hmac.Equal(sig, expected) {
		return 0, false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || a.now().Unix() >= exp {
		return 0, false
	}
	return exp, true
}

func (a *WebAuth) setSessionCookie(w http.ResponseWriter, r *http.Request) {
	exp := a.now().Add(sessionTTL).UTC()
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName,
		Value:    a.signToken(exp.Unix()),
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
		Expires:  exp,
	})
}

func (a *WebAuth) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

// Authenticated 检查请求是否携带有效的会话 Cookie 或兼容 API 调用的 Authorization Basic 头。
func (a *WebAuth) Authenticated(r *http.Request) (valid bool, shouldRenew bool) {
	if c, err := r.Cookie(a.cookieName); err == nil && c.Value != "" {
		if exp, ok := a.verifyToken(c.Value); ok {
			remaining := time.Unix(exp, 0).Sub(a.now())
			return true, remaining < (sessionTTL - sessionRenewAfter)
		}
	}
	if u, p, ok := r.BasicAuth(); ok && a.checkCredentials(u, p) {
		return true, false
	}
	return false, false
}

// Wrap 包装业务路由：未登录访问首页时直接返回内嵌登录页，彻底移除 WWW-Authenticate 原生弹窗。
func (a *WebAuth) Wrap(next http.Handler) http.Handler {
	loginPage := renderLoginPage(a.title, a.subtitle)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")

		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}

		if r.URL.Path == "/api/login" && r.Method == http.MethodPost {
			if !validAuthOrigin(r) {
				writeAuthJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源无效"})
				return
			}
			var req struct {
				Username string `json:"username"`
				Password string `json:"password"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			if err := dec.Decode(&req); err != nil {
				writeAuthJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
				return
			}
			if !a.checkCredentials(strings.TrimSpace(req.Username), req.Password) {
				writeAuthJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
				return
			}
			a.setSessionCookie(w, r)
			writeAuthJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}

		if r.URL.Path == "/api/logout" && r.Method == http.MethodPost {
			if !validAuthOrigin(r) {
				writeAuthJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源无效"})
				return
			}
			a.clearSessionCookie(w, r)
			writeAuthJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}

		ok, renew := a.Authenticated(r)
		if r.URL.Path == "/api/session" && r.Method == http.MethodGet {
			if !ok {
				writeAuthJSON(w, http.StatusUnauthorized, map[string]bool{"authenticated": false})
				return
			}
			if renew {
				a.setSessionCookie(w, r)
			}
			writeAuthJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
			return
		}

		if !ok {
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				(r.URL.Path == "/" || r.URL.Path == "") &&
				!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(loginPage)
				}
				return
			}
			writeAuthJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录或会话已过期"})
			return
		}

		if renew && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			a.setSessionCookie(w, r)
		}
		next.ServeHTTP(w, r)
	})
}

func validAuthOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && strings.EqualFold(parsed.Host, r.Host)
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func writeAuthJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func renderLoginPage(title, subtitle string) []byte {
	safeTitle := html.EscapeString(title)
	safeSubtitle := html.EscapeString(subtitle)
	page := fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s · 登录</title>
<style>
  :root {
    color-scheme: dark;
    --bg: #0b1018;
    --card: #111923;
    --field: #0d1520;
    --line: #243142;
    --text: #e9eff6;
    --muted: #94a6bb;
    --accent: #78adff;
    --danger: #ff8490;
  }
  *, *::before, *::after { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100dvh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px 16px;
    background: radial-gradient(circle at 50%% 0%%, #162336 0%%, var(--bg) 62%%);
    color: var(--text);
    font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft Yahei", sans-serif;
  }
  .login-card {
    width: 100%%;
    max-width: 380px;
    background: var(--card);
    border: 1px solid var(--line);
    border-radius: 14px;
    padding: 26px 22px 24px;
    box-shadow: 0 20px 48px rgba(0, 0, 0, 0.45);
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 12px;
    margin-bottom: 20px;
  }
  .brand-mark {
    display: grid;
    place-items: center;
    width: 38px;
    height: 38px;
    border-radius: 9px;
    background: #1c304d;
    color: var(--accent);
    font-weight: 750;
    font-size: 14px;
    flex-shrink: 0;
  }
  .brand h1 {
    margin: 0;
    font-size: 17px;
    line-height: 1.25;
  }
  .brand p {
    margin: 2px 0 0;
    font-size: 12px;
    color: var(--muted);
  }
  form {
    display: grid;
    gap: 14px;
  }
  label {
    display: grid;
    gap: 6px;
    font-size: 13px;
    color: var(--muted);
  }
  .pwd-wrap {
    position: relative;
    display: flex;
    align-items: center;
  }
  input {
    width: 100%%;
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 11px 12px;
    background: var(--field);
    color: var(--text);
    font: inherit;
    font-size: 16px;
    outline: none;
    transition: border-color .15s;
  }
  .pwd-wrap input {
    padding-right: 58px;
  }
  input:focus {
    border-color: var(--accent);
  }
  .toggle-pwd {
    position: absolute;
    right: 6px;
    border: 0;
    background: transparent;
    color: var(--muted);
    font-size: 12px;
    padding: 6px 8px;
    cursor: pointer;
    border-radius: 5px;
  }
  .toggle-pwd:hover {
    color: var(--text);
  }
  .submit-btn {
    margin-top: 4px;
    width: 100%%;
    border: 0;
    border-radius: 8px;
    padding: 12px;
    background: var(--accent);
    color: #0e1726;
    font: inherit;
    font-size: 15px;
    font-weight: 650;
    cursor: pointer;
    transition: opacity .15s;
  }
  .submit-btn:disabled {
    opacity: .6;
    cursor: default;
  }
  .hint {
    margin: 2px 0 0;
    font-size: 12px;
    color: var(--muted);
    text-align: center;
  }
  .error-msg {
    margin: 0;
    padding: 9px 11px;
    border-radius: 7px;
    background: rgba(255, 132, 144, 0.12);
    border: 1px solid rgba(255, 132, 144, 0.35);
    color: var(--danger);
    font-size: 13px;
    text-align: center;
  }
  [hidden] { display: none !important; }
</style>
</head>
<body>
  <main class="login-card">
    <div class="brand">
      <span class="brand-mark" aria-hidden="true">CS</span>
      <div>
        <h1>%s</h1>
        <p>%s</p>
      </div>
    </div>
    <form id="login-form" autocomplete="on">
      <label>
        <span>管理账号</span>
        <input id="username" name="username" type="text" autocomplete="username" autocapitalize="none" autocorrect="off" spellcheck="false" placeholder="默认 admin" required autofocus>
      </label>
      <label>
        <span>管理密码</span>
        <div class="pwd-wrap">
          <input id="password" name="password" type="password" autocomplete="current-password" placeholder="输入管理密码" required>
          <button type="button" class="toggle-pwd" id="toggle-pwd" aria-label="切换密码显示">显示</button>
        </div>
      </label>
      <p id="error-msg" class="error-msg" role="alert" hidden></p>
      <button type="submit" class="submit-btn" id="submit-btn">登录控制台</button>
      <p class="hint">登录成功后将在本设备保持 30 天免重复输入</p>
    </form>
  </main>
<script>
(() => {
  const form = document.getElementById('login-form');
  const userEl = document.getElementById('username');
  const pwdEl = document.getElementById('password');
  const toggleBtn = document.getElementById('toggle-pwd');
  const submitBtn = document.getElementById('submit-btn');
  const errEl = document.getElementById('error-msg');
  let savedUser = '';
  try { savedUser = localStorage.getItem('cs_last_user') || ''; } catch {}
  if (savedUser && !userEl.value) {
    userEl.value = savedUser;
    pwdEl.focus();
  }
  toggleBtn.addEventListener('click', () => {
    const show = pwdEl.type === 'password';
    pwdEl.type = show ? 'text' : 'password';
    toggleBtn.textContent = show ? '隐藏' : '显示';
  });
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    errEl.hidden = true;
    submitBtn.disabled = true;
    submitBtn.textContent = '正在验证…';
    const base = location.pathname.endsWith('/') ? location.pathname : location.pathname + '/';
    try {
      const username = userEl.value.trim();
      const res = await fetch(base + 'api/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify({ username, password: pwdEl.value }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(data.error || '登录失败，请重试');
      }
      try { localStorage.setItem('cs_last_user', username); } catch {}
      location.reload();
    } catch (err) {
      errEl.textContent = err.message || '网络异常，请稍后重试';
      errEl.hidden = false;
      submitBtn.disabled = false;
      submitBtn.textContent = '登录控制台';
    }
  });
})();
</script>
</body>
</html>`, safeTitle, safeTitle, safeSubtitle)
	return []byte(page)
}
