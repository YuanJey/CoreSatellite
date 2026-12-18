package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dockerNetwork = "gw_net"
	dockerSock    = "/var/run/docker.sock"
	adminPrefix   = "/_admin"
	sessionCookie = "gw_admin_session"
)

type QuantInstance struct {
	ContainerID   string   `json:"container_id"`
	ContainerName string   `json:"container_name"`
	Remark        string   `json:"remark"`
	Image         string   `json:"image"`
	Slug          string   `json:"slug"`
	InternalPort  string   `json:"internal_port"`
	TargetAddr    string   `json:"target_addr"`
	State         string   `json:"state"`
	StatusText    string   `json:"status_text"`
	Created       int64    `json:"created"`
	Env           []string `json:"env"`
	Binds         []string `json:"binds"`
}

type Gateway struct {
	mu            sync.RWMutex
	routes        map[string]QuantInstance
	sessions      map[string]time.Time
	dockerClient  *http.Client
	adminPassword string
}

func NewGateway(adminPassword string) *Gateway {
	transport := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", dockerSock)
		},
	}
	return &Gateway{
		routes:        make(map[string]QuantInstance),
		sessions:      make(map[string]time.Time),
		dockerClient:  &http.Client{Transport: transport, Timeout: 60 * time.Second},
		adminPassword: adminPassword,
	}
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *Gateway) dockerReq(method, path string, body any) ([]byte, int, error) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://docker"+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.dockerClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return data, resp.StatusCode, err
}

func (g *Gateway) ensureNetwork() error {
	payload := map[string]any{
		"Name":           dockerNetwork,
		"CheckDuplicate": true,
		"Driver":         "bridge",
	}
	_, code, err := g.dockerReq("POST", "/networks/create", payload)
	if err != nil {
		return err
	}
	if code != http.StatusCreated && code != http.StatusConflict {
		return fmt.Errorf("create network failed: status %d", code)
	}
	return nil
}

// 从 Docker Daemon 同步所有托管的量化容器状态
func (g *Gateway) syncRoutes() {
	data, code, err := g.dockerReq("GET", "/containers/json?all=true", nil)
	if err != nil || code != http.StatusOK {
		log.Printf("syncRoutes error: code=%d err=%v", code, err)
		return
	}

	var containers []struct {
		ID      string            `json:"Id"`
		Names   []string          `json:"Names"`
		Image   string            `json:"Image"`
		State   string            `json:"State"`
		Status  string            `json:"Status"`
		Created int64             `json:"Created"`
		Labels  map[string]string `json:"Labels"`
		Network struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}

	if err := json.Unmarshal(data, &containers); err != nil {
		log.Printf("unmarshal error: %v", err)
		return
	}

	nextRoutes := make(map[string]QuantInstance)
	for _, c := range containers {
		slug, ok := c.Labels["gw.slug"]
		if !ok || slug == "" {
			continue
		}
		port := c.Labels["gw.port"]
		if port == "" {
			port = "80"
		}
		ip := ""
		if netInfo, exists := c.Network.Networks[dockerNetwork]; exists {
			ip = netInfo.IPAddress
		}
		name := c.ID[:12]
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		targetAddr := ""
		if ip != "" {
			targetAddr = net.JoinHostPort(ip, port)
		}
		nextRoutes[slug] = QuantInstance{
			ContainerID:   c.ID[:12],
			ContainerName: name,
			Remark:        c.Labels["gw.remark"],
			Image:         c.Image,
			Slug:          slug,
			InternalPort:  port,
			TargetAddr:    targetAddr,
			State:         c.State,
			StatusText:    c.Status,
			Created:       c.Created,
		}
	}

	g.mu.Lock()
	g.routes = nextRoutes
	g.mu.Unlock()
}

type CreateReq struct {
	Remark       string   `json:"remark"`
	Image        string   `json:"image"`
	InternalPort string   `json:"internal_port"`
	CustomSlug   string   `json:"custom_slug"`
	Env          []string `json:"env"`
	Binds        []string `json:"binds"`
	MemoryMB     int64    `json:"memory_mb"`
}

func (g *Gateway) createInstance(req CreateReq) (QuantInstance, error) {
	port := strings.TrimSpace(req.InternalPort)
	if port == "" {
		port = "80"
	}

	slug := strings.Trim(strings.TrimSpace(req.CustomSlug), "/")
	if slug == "" {
		slug = randomHex(6) // 12位随机路径，如 8f3a9c12e4b0
	}
	if strings.HasPrefix(slug, "_") || strings.Contains(slug, "/") {
		return QuantInstance{}, fmt.Errorf("路径不能以 _ 开头或包含斜杠")
	}

	g.mu.RLock()
	_, dup := g.routes[slug]
	g.mu.RUnlock()
	if dup {
		return QuantInstance{}, fmt.Errorf("路径 /%s 已被占用", slug)
	}

	hostConfig := map[string]any{
		"NetworkMode": dockerNetwork,
		"RestartPolicy": map[string]any{
			"Name": "unless-stopped",
		},
	}
	if len(req.Binds) > 0 {
		hostConfig["Binds"] = req.Binds
	}
	if req.MemoryMB > 0 {
		hostConfig["Memory"] = req.MemoryMB * 1024 * 1024
	}

	payload := map[string]any{
		"Image": req.Image,
		"Env":   req.Env,
		"Labels": map[string]string{
			"gw.slug":   slug,
			"gw.port":   port,
			"gw.remark": req.Remark,
		},
		"HostConfig": hostConfig,
	}

	containerName := "quant-" + slug
	data, code, err := g.dockerReq("POST", "/containers/create?name="+url.QueryEscape(containerName), payload)
	if err != nil {
		return QuantInstance{}, err
	}
	if code != http.StatusCreated {
		return QuantInstance{}, fmt.Errorf("创建容器失败 (%d): %s", code, string(data))
	}

	var created struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(data, &created)

	_, startCode, err := g.dockerReq("POST", "/containers/"+created.ID+"/start", nil)
	if err != nil || (startCode != http.StatusNoContent && startCode != http.StatusNotModified) {
		return QuantInstance{}, fmt.Errorf("启动容器失败 (%d): %v", startCode, err)
	}

	g.syncRoutes()
	g.mu.RLock()
	inst := g.routes[slug]
	g.mu.RUnlock()
	return inst, nil
}

func (g *Gateway) containerAction(slug, action string) error {
	g.mu.RLock()
	inst, ok := g.routes[slug]
	g.mu.RUnlock()
	if !ok {
		return fmt.Errorf("实例不存在")
	}

	var path string
	method := "POST"
	switch action {
	case "start":
		path = "/containers/" + inst.ContainerID + "/start"
	case "stop":
		path = "/containers/" + inst.ContainerID + "/stop?t=10"
	case "restart":
		path = "/containers/" + inst.ContainerID + "/restart?t=10"
	case "delete":
		method = "DELETE"
		path = "/containers/" + inst.ContainerID + "?force=true"
	default:
		return fmt.Errorf("未知操作")
	}

	data, code, err := g.dockerReq(method, path, nil)
	if err != nil {
		return err
	}
	if code >= 400 && code != http.StatusNotModified {
		return fmt.Errorf("操作失败 (%d): %s", code, string(data))
	}
	g.syncRoutes()
	return nil
}

// 解析 Docker 容器日志（自动剥离非 TTY 模式下的 8 字节多路复用帧头）
func (g *Gateway) getContainerLogs(slug string, tail int) (string, error) {
	g.mu.RLock()
	inst, ok := g.routes[slug]
	g.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("实例不存在")
	}

	path := fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&timestamps=1&tail=%d", inst.ContainerID, tail)
	raw, code, err := g.dockerReq("GET", path, nil)
	if err != nil || code != http.StatusOK {
		return "", fmt.Errorf("读取日志失败 (%d): %v", code, err)
	}

	var out bytes.Buffer
	idx := 0
	for idx+8 <= len(raw) {
		streamType := raw[idx]
		if (streamType == 1 || streamType == 2) && raw[idx+1] == 0 && raw[idx+2] == 0 && raw[idx+3] == 0 {
			frameLen := int(binary.BigEndian.Uint32(raw[idx+4 : idx+8]))
			idx += 8
			if idx+frameLen > len(raw) {
				out.Write(raw[idx:])
				break
			}
			out.Write(raw[idx : idx+frameLen])
			idx += frameLen
		} else {
			// 容器开启了 TTY，直接输出原始字节
			return string(raw), nil
		}
	}
	return out.String(), nil
}

// 核心反向代理：支持 HTTP + WebSocket + SSE
func (g *Gateway) proxyToTarget(w http.ResponseWriter, r *http.Request, target QuantInstance, strippedPath string, setCookie bool) {
	if target.State != "running" || target.TargetAddr == "" {
		http.Error(w, fmt.Sprintf("Quant container [%s] is %s", target.Slug, target.State), http.StatusBadGateway)
		return
	}

	targetURL := &url.URL{
		Scheme: "http",
		Host:   target.TargetAddr,
	}

	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.FlushInterval = -1

	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = strippedPath
		req.URL.RawPath = ""
		req.Header.Set("X-Forwarded-Prefix", "/"+target.Slug)
		req.Header.Set("X-Forwarded-Host", r.Host)
	}

	if setCookie {
		proxy.ModifyResponse = func(resp *http.Response) error {
			resp.Header.Add("Set-Cookie", fmt.Sprintf("gw_route=%s; Path=/; HttpOnly; SameSite=Lax", target.Slug))
			return nil
		}
	}

	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		log.Printf("proxy error [%s -> %s]: %v", target.Slug, target.TargetAddr, err)
		http.Error(rw, "Quant backend unreachable", http.StatusBadGateway)
	}

	proxy.ServeHTTP(w, r)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. 运维管理台入口
	if strings.HasPrefix(r.URL.Path, adminPrefix) {
		g.handleAdmin(w, r)
		return
	}

	// 2. 精确匹配路径前缀: /<slug>/...
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	slug := parts[0]

	g.mu.RLock()
	target, exists := g.routes[slug]
	g.mu.RUnlock()

	if exists {
		// 补全尾斜杠 /<slug> -> /<slug>/，保障前端相对路径资源正常加载
		if r.URL.Path == "/"+slug && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			redirectURL := "/" + slug + "/"
			if r.URL.RawQuery != "" {
				redirectURL += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, redirectURL, http.StatusFound)
			return
		}
		restPath := "/"
		if len(parts) == 2 && parts[1] != "" {
			restPath = "/" + parts[1]
		}
		g.proxyToTarget(w, r, target, restPath, true)
		return
	}

	// 3. 兜底匹配 A（针对已有前端写死 /api/... 或 /assets/... 的多标签页隔离）：从 Referer 解析 slug
	if ref := r.Referer(); ref != "" {
		if refURL, err := url.Parse(ref); err == nil {
			refParts := strings.SplitN(strings.TrimPrefix(refURL.Path, "/"), "/", 2)
			if len(refParts) > 0 && refParts[0] != "" {
				g.mu.RLock()
				refTarget, ok := g.routes[refParts[0]]
				g.mu.RUnlock()
				if ok {
					g.proxyToTarget(w, r, refTarget, r.URL.Path, false)
					return
				}
			}
		}
	}

	// 4. 兜底匹配 B（针对未携带 Referer 的根路径 /ws 请求）：从 gw_route Cookie 解析 slug
	if cookie, err := r.Cookie("gw_route"); err == nil && cookie.Value != "" {
		g.mu.RLock()
		cookieTarget, ok := g.routes[cookie.Value]
		g.mu.RUnlock()
		if ok {
			g.proxyToTarget(w, r, cookieTarget, r.URL.Path, false)
			return
		}
	}

	http.NotFound(w, r)
}

func (g *Gateway) isAuthenticated(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	g.mu.RLock()
	exp, ok := g.sessions[c.Value]
	g.mu.RUnlock()
	if !ok || time.Now().After(exp) {
		return false
	}
	return true
}

func (g *Gateway) handleAdmin(w http.ResponseWriter, r *http.Request) {
	subPath := strings.TrimPrefix(r.URL.Path, adminPrefix)

	// 登录接口
	if subPath == "/api/login" && r.Method == http.MethodPost {
		var req struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Password != g.adminPassword {
			http.Error(w, "密码错误", http.StatusUnauthorized)
			return
		}
		sid := randomHex(16)
		g.mu.Lock()
		g.sessions[sid] = time.Now().Add(7 * 24 * time.Hour)
		g.mu.Unlock()

		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookie,
			Value:    sid,
			Path:     adminPrefix,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   7 * 86400,
		})
		w.WriteHeader(http.StatusOK)
		return
	}

	// 页面入口（未登录返回登录页，已登录返回运维台）
	if subPath == "" || subPath == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if !g.isAuthenticated(r) {
			_, _ = w.Write([]byte(loginHTML))
		} else {
			_, _ = w.Write([]byte(adminHTML))
		}
		return
	}

	// 以下 API 全部需要登录鉴权
	if !g.isAuthenticated(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch {
	case subPath == "/api/instances" && r.Method == http.MethodGet:
		g.syncRoutes()
		g.mu.RLock()
		list := make([]QuantInstance, 0, len(g.routes))
		for _, v := range g.routes {
			list = append(list, v)
		}
		g.mu.RUnlock()
		sort.Slice(list, func(i, j int) bool { return list[i].Created > list[j].Created })
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)

	case subPath == "/api/instances" && r.Method == http.MethodPost:
		var req CreateReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Image) == "" {
			http.Error(w, "镜像名称不能为空", http.StatusBadRequest)
			return
		}
		inst, err := g.createInstance(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(inst)

	case strings.HasPrefix(subPath, "/api/instances/") && r.Method == http.MethodPost:
		// 格式: /api/instances/<slug>/<action>
		rest := strings.TrimPrefix(subPath, "/api/instances/")
		segs := strings.SplitN(rest, "/", 2)
		if len(segs) != 2 {
			http.NotFound(w, r)
			return
		}
		if err := g.containerAction(segs[0], segs[1]); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)

	case strings.HasPrefix(subPath, "/api/logs/") && r.Method == http.MethodGet:
		slug := strings.TrimPrefix(subPath, "/api/logs/")
		tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
		if tail <= 0 {
			tail = 200
		}
		logs, err := g.getContainerLogs(slug, tail)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(logs))

	default:
		http.NotFound(w, r)
	}
}

const loginHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>量化容器运维台 - 登录</title>
<style>
  body { margin: 0; height: 100vh; display: flex; align-items: center; justify-content: center; background: #0b0f19; color: #e2e8f0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
  .box { background: #131a2a; border: 1px solid #1e293b; padding: 2rem; border-radius: 12px; width: 340px; box-shadow: 0 20px 40px rgba(0,0,0,0.4); }
  h2 { margin: 0 0 1.25rem; font-size: 1.25rem; text-align: center; }
  input { width: 100%; box-sizing: border-box; padding: 0.7rem 0.9rem; border-radius: 8px; border: 1px solid #334155; background: #0b0f19; color: #fff; margin-bottom: 1rem; font-size: 0.95rem; }
  button { width: 100%; padding: 0.7rem; border-radius: 8px; border: none; background: #2563eb; color: #fff; font-weight: 600; cursor: pointer; font-size: 0.95rem; }
  button:hover { background: #1d4ed8; }
  .err { color: #f87171; font-size: 0.85rem; margin-top: 0.75rem; text-align: center; }
</style>
</head>
<body>
  <div class="box">
    <h2>量化容器运维平台</h2>
    <input id="pwd" type="password" placeholder="输入管理密码" onkeydown="if(event.key==='Enter')login()" />
    <button onclick="login()">进入控制台</button>
    <div id="err" class="err"></div>
  </div>
<script>
async function login() {
  const password = document.getElementById('pwd').value;
  const res = await fetch('/_admin/api/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password })
  });
  if (res.ok) location.reload();
  else document.getElementById('err').innerText = '密码错误';
}
</script>
</body>
</html>`

const adminHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>量化容器运维管理平台</title>
<style>
  :root { --bg: #0b0f19; --card: #131a2a; --border: #1e293b; --text: #e2e8f0; --muted: #94a3b8; --primary: #2563eb; }
  body { margin: 0; background: var(--bg); color: var(--text); font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
  .header { background: var(--card); border-bottom: 1px solid var(--border); padding: 1rem 2rem; display: flex; justify-content: space-between; align-items: center; }
  .header h1 { margin: 0; font-size: 1.15rem; display: flex; align-items: center; gap: 0.5rem; }
  .container { max-width: 1200px; margin: 1.5rem auto; padding: 0 1.5rem; }
  .toolbar { display: flex; justify-content: space-between; align-items: center; margin-bottom: 1rem; }
  button { padding: 0.5rem 0.9rem; border-radius: 6px; border: 1px solid var(--border); background: #1e293b; color: #f8fafc; cursor: pointer; font-size: 0.85rem; font-weight: 500; transition: 0.15s; }
  button:hover { background: #334155; }
  button.primary { background: var(--primary); border-color: var(--primary); }
  button.primary:hover { background: #1d4ed8; }
  button.danger { background: rgba(220, 38, 38, 0.15); border-color: #7f1d1d; color: #fca5a5; }
  button.danger:hover { background: #dc2626; color: #fff; }
  button.sm { padding: 0.3rem 0.6rem; font-size: 0.8rem; }
  .card { background: var(--card); border: 1px solid var(--border); border-radius: 10px; overflow: hidden; }
  table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
  th, td { text-align: left; padding: 0.85rem 1rem; border-bottom: 1px solid var(--border); }
  th { color: var(--muted); font-weight: 600; font-size: 0.8rem; text-transform: uppercase; background: rgba(15, 23, 42, 0.5); }
  .badge { padding: 0.2rem 0.55rem; border-radius: 999px; font-size: 0.75rem; font-weight: 600; }
  .badge.running { background: rgba(16, 185, 129, 0.15); color: #34d399; }
  .badge.exited { background: rgba(239, 68, 68, 0.15); color: #f87171; }
  .url-box { display: flex; align-items: center; gap: 0.4rem; font-family: ui-monospace, monospace; }
  .url-box a { color: #38bdf8; text-decoration: none; }
  .url-box a:hover { text-decoration: underline; }
  .actions { display: flex; gap: 0.4rem; flex-wrap: wrap; }
  /* Modal */
  .modal-bg { display: none; position: fixed; inset: 0; background: rgba(0,0,0,0.7); align-items: center; justify-content: center; z-index: 50; }
  .modal-bg.open { display: flex; }
  .modal { background: var(--card); border: 1px solid var(--border); border-radius: 12px; width: 540px; max-width: 92vw; padding: 1.5rem; max-height: 90vh; overflow-y: auto; }
  .modal.wide { width: 860px; }
  .modal h3 { margin: 0 0 1rem; font-size: 1.1rem; }
  .form-group { margin-bottom: 0.9rem; }
  .form-group label { display: block; font-size: 0.82rem; color: var(--muted); margin-bottom: 0.35rem; }
  .form-group input, .form-group textarea { width: 100%; box-sizing: border-box; padding: 0.6rem 0.75rem; border-radius: 6px; border: 1px solid #334155; background: var(--bg); color: #fff; font-family: inherit; font-size: 0.9rem; }
  .form-group textarea { font-family: ui-monospace, monospace; font-size: 0.82rem; resize: vertical; }
  .row-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 0.75rem; }
  .modal-footer { display: flex; justify-content: flex-end; gap: 0.6rem; margin-top: 1.25rem; }
  pre.log-view { background: #05080f; border: 1px solid var(--border); padding: 1rem; border-radius: 8px; height: 420px; overflow: auto; font-family: ui-monospace, monospace; font-size: 0.8rem; line-height: 1.45; color: #cbd5e1; white-space: pre-wrap; word-break: break-all; }
</style>
</head>
<body>
  <div class="header">
    <h1>量化策略容器运维平台</h1>
    <span style="font-size: 0.82rem; color: var(--muted);">单端口多路径网关 (HTTP + WebSocket)</span>
  </div>

  <div class="container">
    <div class="toolbar">
      <div style="color: var(--muted); font-size: 0.88rem;">共 <strong id="count" style="color:#fff;">0</strong> 个量化实例</div>
      <div style="display:flex; gap:0.5rem;">
        <button onclick="loadInstances()">刷新状态</button>
        <button class="primary" onclick="openCreateModal()">+ 部署新量化容器</button>
      </div>
    </div>

    <div class="card">
      <table>
        <thead>
          <tr>
            <th>策略备注 / 容器</th>
            <th>随机访问入口 (80端口)</th>
            <th>镜像版本</th>
            <th>状态</th>
            <th>运维操作</th>
          </tr>
        </thead>
        <tbody id="tbody"></tbody>
      </table>
    </div>
  </div>

  <!-- 创建容器弹窗 -->
  <div id="createModal" class="modal-bg">
    <div class="modal">
      <h3>部署量化容器实例</h3>
      <div class="row-2">
        <div class="form-group">
          <label>实例备注（区分策略/账号）</label>
          <input id="f_remark" placeholder="例如：ETH趋势-主账号" />
        </div>
        <div class="form-group">
          <label>容器内部 Web 端口</label>
          <input id="f_port" value="80" placeholder="例如：80 或 8080" />
        </div>
      </div>
      <div class="form-group">
        <label>Docker 镜像名称 *</label>
        <input id="f_image" placeholder="例如：my-quant-bot:latest" />
      </div>
      <div class="row-2">
        <div class="form-group">
          <label>随机访问路径（留空自动生成12位随机串）</label>
          <input id="f_slug" placeholder="留空自动生成" />
        </div>
        <div class="form-group">
          <label>内存上限 MB（可选，防单容器异常溢出）</label>
          <input id="f_mem" type="number" placeholder="例如：512" />
        </div>
      </div>
      <div class="form-group">
        <label>环境变量（每行一个 KEY=VALUE，用于传入 API Key / 策略参数）</label>
        <textarea id="f_env" rows="4" placeholder="EXCHANGE=OKX&#10;API_KEY=xxx&#10;API_SECRET=yyy&#10;SYMBOL=ETH-USDT-SWAP"></textarea>
      </div>
      <div class="form-group">
        <label>目录挂载（每行一个 宿主机路径:容器内路径，用于持久化数据库/配置）</label>
        <textarea id="f_binds" rows="2" placeholder="/data/quant/eth_main:/app/data"></textarea>
      </div>
      <div class="modal-footer">
        <button onclick="closeModal('createModal')">取消</button>
        <button class="primary" onclick="submitCreate()">创建并启动</button>
      </div>
    </div>
  </div>

  <!-- 实时日志弹窗 -->
  <div id="logModal" class="modal-bg">
    <div class="modal wide">
      <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:0.75rem;">
        <h3 id="logTitle" style="margin:0;">容器运行日志</h3>
        <div style="display:flex; gap:0.5rem;">
          <button class="sm" onclick="refreshLogs()">刷新日志</button>
          <button class="sm" onclick="closeModal('logModal')">关闭</button>
        </div>
      </div>
      <pre id="logContent" class="log-view">加载中...</pre>
    </div>
  </div>

<script>
let currentLogSlug = '';

function openCreateModal() {
  document.getElementById('createModal').classList.add('open');
}
function closeModal(id) {
  document.getElementById(id).classList.remove('open');
}

function copyUrl(url) {
  navigator.clipboard.writeText(url);
}

async function loadInstances() {
  const res = await fetch('/_admin/api/instances');
  if (res.status === 401) return location.reload();
  const list = await res.json();
  document.getElementById('count').innerText = list.length;
  const tbody = document.getElementById('tbody');
  if (!list.length) {
    tbody.innerHTML = '<tr><td colspan="5" style="text-align:center;color:var(--muted);padding:2rem;">暂无运行中的量化实例，点击右上角「部署新量化容器」</td></tr>';
    return;
  }
  tbody.innerHTML = list.map(item => {
    const fullUrl = location.origin + '/' + item.slug + '/';
    const isRun = item.state === 'running';
    return '<tr>' +
      '<td><div style="font-weight:600;">' + (item.remark || '未命名实例') + '</div>' +
      '<div style="font-size:0.78rem;color:var(--muted);">' + item.container_name + ' (:' + item.internal_port + ')</div></td>' +
      '<td><div class="url-box"><a href="' + fullUrl + '" target="_blank">/' + item.slug + '/</a>' +
      '<button class="sm" onclick="copyUrl(\'' + fullUrl + '\')">复制</button></div></td>' +
      '<td style="font-family:monospace;font-size:0.82rem;">' + item.image + '</td>' +
      '<td><span class="badge ' + (isRun ? 'running' : 'exited') + '">' + item.state + '</span>' +
      '<div style="font-size:0.75rem;color:var(--muted);margin-top:2px;">' + item.status_text + '</div></td>' +
      '<td><div class="actions">' +
        '<button class="sm" onclick="viewLogs(\'' + item.slug + '\',\'' + (item.remark || item.slug) + '\')">日志</button>' +
        (isRun
          ? '<button class="sm" onclick="doAction(\'' + item.slug + '\',\'restart\')">重启</button>' +
            '<button class="sm" onclick="doAction(\'' + item.slug + '\',\'stop\')">停止</button>'
          : '<button class="sm primary" onclick="doAction(\'' + item.slug + '\',\'start\')">启动</button>') +
        '<button class="sm danger" onclick="delInstance(\'' + item.slug + '\')">销毁</button>' +
      '</div></td>' +
    '</tr>';
  }).join('');
}

async function submitCreate() {
  const image = document.getElementById('f_image').value.trim();
  if (!image) return alert('请输入 Docker 镜像名称');
  const payload = {
    remark: document.getElementById('f_remark').value.trim(),
    internal_port: document.getElementById('f_port').value.trim() || '80',
    image: image,
    custom_slug: document.getElementById('f_slug').value.trim(),
    memory_mb: parseInt(document.getElementById('f_mem').value || '0', 10),
    env: document.getElementById('f_env').value.split('\n').map(s => s.trim()).filter(Boolean),
    binds: document.getElementById('f_binds').value.split('\n').map(s => s.trim()).filter(Boolean)
  };
  const res = await fetch('/_admin/api/instances', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload)
  });
  if (!res.ok) return alert(await res.text());
  closeModal('createModal');
  loadInstances();
}

async function doAction(slug, action) {
  const res = await fetch('/_admin/api/instances/' + slug + '/' + action, { method: 'POST' });
  if (!res.ok) alert(await res.text());
  loadInstances();
}

async function delInstance(slug) {
  if (!confirm('确认销毁该量化容器实例？挂载在宿主机的数据目录不会被删除。')) return;
  const res = await fetch('/_admin/api/instances/' + slug + '/delete', { method: 'POST' });
  if (!res.ok) alert(await res.text());
  loadInstances();
}

async function viewLogs(slug, title) {
  currentLogSlug = slug;
  document.getElementById('logTitle').innerText = '运行日志 - ' + title;
  document.getElementById('logModal').classList.add('open');
  await refreshLogs();
}

async function refreshLogs() {
  if (!currentLogSlug) return;
  const box = document.getElementById('logContent');
  box.innerText = '正在拉取最新 200 行日志...';
  const res = await fetch('/_admin/api/logs/' + currentLogSlug + '?tail=200');
  box.innerText = res.ok ? (await res.text() || '(暂无日志输出)') : ('读取失败: ' + await res.text());
  box.scrollTop = box.scrollHeight;
}

loadInstances();
setInterval(loadInstances, 10000);
</script>
</body>
</html>`

func main() {
	adminPassword := os.Getenv("ADMIN_PASSWORD")
	if adminPassword == "" {
		adminPassword = "quant_admin_change_me"
	}

	gw := NewGateway(adminPassword)
	if err := gw.ensureNetwork(); err != nil {
		log.Fatalf("初始化 Docker 网络失败: %v", err)
	}
	gw.syncRoutes()

	go func() {
		ticker := time.NewTicker(5 * time.Second)
		for range ticker.C {
			gw.syncRoutes()
		}
	}()

	log.Printf("量化容器运维网关已启动 (:80) | 管理后台: http://localhost/_admin/")
	if err := http.ListenAndServe(":80", gw); err != nil {
		log.Fatal(err)
	}
}