package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var webFS embed.FS

const (
	defaultListen     = "127.0.0.1:13580"
	defaultRepo       = "xgone/mrbland-chromeos-r158"
	defaultCNBRepo    = "mrbland-ota/releases"
	configFilePath    = "/mnt/stateful_partition/etc/mrbland-updater-ui.json"
	otaLockFilePath   = "/mnt/stateful_partition/etc/lsb-release"
	systemLsbPath     = "/etc/lsb-release"
	maxLogLines       = 600
	systemPathEnv     = "PATH=/usr/sbin:/usr/bin:/sbin:/bin:/usr/local/sbin:/usr/local/bin"
	probeMountDirPath = "/tmp/mrbland_ui_probe"
)

type UserConfig struct {
	Source      string                `json:"source"`                 // auto, cnb, github
	Channel     string                `json:"channel"`                // STABLE, BETA
	Mirror      string                `json:"mirror"`                 // GitHub 加速前缀
	Repo        string                `json:"repo"`                   // GitHub 仓库
	CNBRepo     string                `json:"cnb_repo"`               // 腾讯 CNB 镜像仓库
	ScrollRules map[string]ScrollRule `json:"scroll_rules,omitempty"` // 外接触控板/鼠标滚轮翻转规则
}

type SlotInfo struct {
	Slot       string `json:"slot"`
	KernPart   int    `json:"kern_part"`
	RootPart   int    `json:"root_part"`
	Priority   int    `json:"priority"`
	Tries      int    `json:"tries"`
	Successful int    `json:"successful"`
	Active     bool   `json:"active"`
	Version    string `json:"version"`
}

type TaskSnapshot struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Status      string   `json:"status"` // idle, running, success, error
	Stage       string   `json:"stage"`
	Progress    int      `json:"progress"`
	StartedAt   string   `json:"started_at"`
	FinishedAt  string   `json:"finished_at,omitempty"`
	ExitCode    int      `json:"exit_code"`
	NeedsReboot bool     `json:"needs_reboot"`
	Error       string   `json:"error,omitempty"`
	Logs        []string `json:"logs"`
}

type SystemStatus struct {
	Board         string        `json:"board"`
	HWID          string        `json:"hwid"`
	Milestone     string        `json:"milestone"`
	OSVersion     string        `json:"os_version"`
	LocalTag      string        `json:"local_tag"`
	KernelVersion string        `json:"kernel_version"`
	CurRoot       string        `json:"cur_root"`
	IsEMMC        bool          `json:"is_emmc"`
	EMMCDev       string        `json:"emmc_dev"`
	ActiveSlot    string        `json:"active_slot"`
	SlotA         *SlotInfo     `json:"slot_a,omitempty"`
	SlotB         *SlotInfo     `json:"slot_b,omitempty"`
	OTALockActive bool          `json:"ota_lock_active"`
	StateAvailMB  int64         `json:"state_avail_mb"`
	Config        UserConfig    `json:"config"`
	Task          *TaskSnapshot `json:"task"`
}

type CheckResult struct {
	SourceUsed     string `json:"source_used"`
	SourceLabel    string `json:"source_label"`
	LocalTag       string `json:"local_tag"`
	LocalOSVer     string `json:"local_os_version"`
	RemoteTag      string `json:"remote_tag"`
	RemoteOSVer    string `json:"remote_os_version"`
	RemoteChrome   string `json:"remote_chrome_version"`
	Channel        string `json:"channel"`
	IsNewer        bool   `json:"is_newer"`
	IsSame         bool   `json:"is_same"`
	KernelSizeMB   int64  `json:"kernel_size_mb"`
	RootfsSizeMB   int64  `json:"rootfs_size_mb"`
	PublishedAt    string `json:"published_at"`
	ReleaseURL     string `json:"release_url"`
	HasOTAManifest bool   `json:"has_ota_manifest"`
}

type App struct {
	listenAddr string
	listenPort string
	csrfToken  string

	mu            sync.Mutex
	cfgMu         sync.Mutex
	inactiveCache map[string]string // dev -> version desc
	task          TaskSnapshot
	subscribers   map[chan string]struct{}
	scrollMgr     *ScrollManager
}

func newApp(listenAddr string) *App {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		log.Fatalf("生成 CSRF 令牌失败: %v", err)
	}
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		port = "13580"
	}
	return &App{
		listenAddr:    listenAddr,
		listenPort:    port,
		csrfToken:     hex.EncodeToString(buf),
		inactiveCache: make(map[string]string),
		task: TaskSnapshot{
			Status: "idle",
			Logs:   []string{},
		},
		subscribers: make(map[chan string]struct{}),
		scrollMgr:   newScrollManager(),
	}
}

func (a *App) loadConfigLocked() UserConfig {
	cfg := UserConfig{
		Source:  "auto",
		Channel: "STABLE",
		Mirror:  "",
		Repo:    defaultRepo,
		CNBRepo: defaultCNBRepo,
	}
	raw, err := os.ReadFile(configFilePath)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	if cfg.Source != "auto" && cfg.Source != "cnb" && cfg.Source != "github" {
		cfg.Source = "auto"
	}
	if cfg.Channel != "STABLE" && cfg.Channel != "BETA" {
		cfg.Channel = "STABLE"
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		cfg.Repo = defaultRepo
	}
	if strings.TrimSpace(cfg.CNBRepo) == "" {
		cfg.CNBRepo = defaultCNBRepo
	}
	return cfg
}

func (a *App) loadConfig() UserConfig {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.loadConfigLocked()
}

func (a *App) saveConfigLocked(cfg UserConfig) {
	if cfg.Source != "auto" && cfg.Source != "cnb" && cfg.Source != "github" {
		cfg.Source = "auto"
	}
	if cfg.Channel != "STABLE" && cfg.Channel != "BETA" {
		cfg.Channel = "STABLE"
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		cfg.Repo = defaultRepo
	}
	if strings.TrimSpace(cfg.CNBRepo) == "" {
		cfg.CNBRepo = defaultCNBRepo
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(configFilePath), 0o755)
	_ = os.WriteFile(configFilePath, data, 0o644)
}

func (a *App) saveConfig(cfg UserConfig) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.saveConfigLocked(cfg)
}

func (a *App) getScrollRules() map[string]ScrollRule {
	cfg := a.loadConfig()
	res := make(map[string]ScrollRule, len(cfg.ScrollRules))
	for k, v := range cfg.ScrollRules {
		res[k] = v
	}
	return res
}

func runCmdOutput(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), systemPathEnv)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func parseKVFile(path string) map[string]string {
	res := make(map[string]string)
	raw, err := os.ReadFile(path)
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			res[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return res
}

func parseCgptInt(emmcDev string, partIdx int, flagName string) int {
	out, err := runCmdOutput(3*time.Second, "cgpt", "show", "-i", strconv.Itoa(partIdx), flagName, emmcDev)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func (a *App) probeSlotVersion(dev string, force bool) string {
	a.mu.Lock()
	if !force {
		if cached, ok := a.inactiveCache[dev]; ok {
			a.mu.Unlock()
			return cached
		}
	}
	a.mu.Unlock()

	desc := "未知或空分区"
	_ = os.MkdirAll(probeMountDirPath, 0o755)
	if _, err := runCmdOutput(4*time.Second, "mount", "-o", "ro", dev, probeMountDirPath); err == nil {
		kv := parseKVFile(filepath.Join(probeMountDirPath, "etc", "lsb-release"))
		if ver := kv["CHROMEOS_RELEASE_VERSION"]; ver != "" {
			ms := kv["CHROMEOS_RELEASE_CHROME_MILESTONE"]
			if ms == "" {
				ms = "?"
			}
			desc = fmt.Sprintf("R%s-%s", ms, ver)
		}
		_, _ = runCmdOutput(3*time.Second, "umount", probeMountDirPath)
	}
	_ = os.Remove(probeMountDirPath)

	a.mu.Lock()
	a.inactiveCache[dev] = desc
	a.mu.Unlock()
	return desc
}

func (a *App) collectStatus(forceProbe bool) SystemStatus {
	lsb := parseKVFile(systemLsbPath)
	ms := lsb["CHROMEOS_RELEASE_CHROME_MILESTONE"]
	osVer := lsb["CHROMEOS_RELEASE_VERSION"]
	if ms == "" {
		ms = "0"
	}
	if osVer == "" {
		osVer = "0.0.0"
	}

	hwid, _ := runCmdOutput(3*time.Second, "crossystem", "hwid")
	kver, _ := runCmdOutput(3*time.Second, "uname", "-r")
	curRoot, _ := runCmdOutput(3*time.Second, "rootdev", "-s")

	lockKV := parseKVFile(otaLockFilePath)
	otaLocked := lockKV["CHROMEOS_RELEASE_VERSION"] == "99999.9.9"

	var availMB int64
	if dfOut, err := runCmdOutput(3*time.Second, "df", "-k", "/mnt/stateful_partition"); err == nil {
		lines := strings.Split(dfOut, "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 4 {
				if kb, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
					availMB = kb / 1024
				}
			}
		}
	}

	st := SystemStatus{
		Board:         "mrbland",
		HWID:          hwid,
		Milestone:     ms,
		OSVersion:     osVer,
		LocalTag:      fmt.Sprintf("R%s-%s", ms, osVer),
		KernelVersion: kver,
		CurRoot:       curRoot,
		ActiveSlot:    "USB",
		OTALockActive: otaLocked,
		StateAvailMB:  availMB,
		Config:        a.loadConfig(),
	}

	if strings.HasPrefix(curRoot, "/dev/mmcblk") && (strings.HasSuffix(curRoot, "p3") || strings.HasSuffix(curRoot, "p5")) {
		st.IsEMMC = true
		var emmcDev string
		if strings.HasSuffix(curRoot, "p3") {
			emmcDev = strings.TrimSuffix(curRoot, "p3")
			st.ActiveSlot = "A"
		} else {
			emmcDev = strings.TrimSuffix(curRoot, "p5")
			st.ActiveSlot = "B"
		}
		st.EMMCDev = emmcDev

		slotA := &SlotInfo{
			Slot:       "A",
			KernPart:   2,
			RootPart:   3,
			Priority:   parseCgptInt(emmcDev, 2, "-P"),
			Tries:      parseCgptInt(emmcDev, 2, "-T"),
			Successful: parseCgptInt(emmcDev, 2, "-S"),
			Active:     st.ActiveSlot == "A",
		}
		slotB := &SlotInfo{
			Slot:       "B",
			KernPart:   4,
			RootPart:   5,
			Priority:   parseCgptInt(emmcDev, 4, "-P"),
			Tries:      parseCgptInt(emmcDev, 4, "-T"),
			Successful: parseCgptInt(emmcDev, 4, "-S"),
			Active:     st.ActiveSlot == "B",
		}
		if slotA.Active {
			slotA.Version = st.LocalTag
			slotB.Version = a.probeSlotVersion(emmcDev+"p5", forceProbe)
		} else {
			slotB.Version = st.LocalTag
			slotA.Version = a.probeSlotVersion(emmcDev+"p3", forceProbe)
		}
		st.SlotA = slotA
		st.SlotB = slotB
	}

	a.mu.Lock()
	cp := a.task
	cp.Logs = append([]string(nil), a.task.Logs...)
	a.mu.Unlock()
	st.Task = &cp

	return st
}

func compareVersions(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

func applyMirror(mirror, rawURL string) string {
	mirror = strings.TrimSpace(mirror)
	if mirror == "" {
		return rawURL
	}
	return strings.TrimRight(mirror, "/") + "/" + rawURL
}

func httpGetJSON(client *http.Client, url string, target any) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "mrbland-updater-ui")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt string    `json:"published_at"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []ghAsset `json:"assets"`
}

type otaManifest struct {
	Tag           string `json:"tag"`
	Milestone     int    `json:"milestone"`
	OSVersion     string `json:"os_version"`
	ChromeVersion string `json:"chrome_version"`
	Channel       string `json:"channel"`
	PublishedAt   string `json:"published_at"`
	ReleaseURL    string `json:"release_url"`
	Kernel        struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
		URL      string `json:"url"`
	} `json:"kernel"`
	Rootfs struct {
		Filename       string `json:"filename"`
		CompressedSize int64  `json:"compressed_size"`
		RawSize        int64  `json:"raw_size"`
		URL            string `json:"url"`
	} `json:"rootfs"`
}

func (a *App) checkFromCNB(channel, cnbRepo string) (*CheckResult, error) {
	if cnbRepo == "" {
		cnbRepo = defaultCNBRepo
	}
	chDir := "stable"
	if channel == "BETA" {
		chDir = "beta"
	}
	client := &http.Client{Timeout: 12 * time.Second}
	mfURL := fmt.Sprintf("https://cnb.cool/%s/-/git/raw/main/%s/ota-manifest.json", cnbRepo, chDir)
	var mf otaManifest
	if err := httpGetJSON(client, mfURL, &mf); err != nil {
		return nil, fmt.Errorf("连接腾讯 CNB 镜像源失败: %w", err)
	}
	if mf.Tag == "" || mf.OSVersion == "" {
		return nil, errors.New("CNB 镜像清单内容无效")
	}
	lsb := parseKVFile(systemLsbPath)
	localOS := lsb["CHROMEOS_RELEASE_VERSION"]
	localMS := lsb["CHROMEOS_RELEASE_CHROME_MILESTONE"]
	localTag := fmt.Sprintf("R%s-%s", localMS, localOS)

	relURL := mf.ReleaseURL
	if relURL == "" {
		relURL = fmt.Sprintf("https://cnb.cool/%s/-/releases/tag/%s", cnbRepo, mf.Tag)
	}
	cmp := compareVersions(localOS, mf.OSVersion)
	return &CheckResult{
		SourceUsed:     "cnb",
		SourceLabel:    "腾讯 CNB 国内高速源",
		LocalTag:       localTag,
		LocalOSVer:     localOS,
		RemoteTag:      mf.Tag,
		RemoteOSVer:    mf.OSVersion,
		RemoteChrome:   mf.ChromeVersion,
		Channel:        mf.Channel,
		IsNewer:        cmp < 0,
		IsSame:         cmp == 0,
		KernelSizeMB:   mf.Kernel.Size / (1024 * 1024),
		RootfsSizeMB:   mf.Rootfs.CompressedSize / (1024 * 1024),
		PublishedAt:    mf.PublishedAt,
		ReleaseURL:     relURL,
		HasOTAManifest: true,
	}, nil
}

func (a *App) checkFromGitHub(channel, mirror, repo string) (*CheckResult, error) {
	if repo == "" {
		repo = defaultRepo
	}
	client := &http.Client{Timeout: 20 * time.Second}

	var rel ghRelease
	if channel == "BETA" {
		var list []ghRelease
		if err := httpGetJSON(client, fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=10", repo), &list); err != nil {
			return nil, fmt.Errorf("获取 GitHub Releases 列表失败: %w", err)
		}
		if len(list) == 0 {
			return nil, errors.New("仓库中尚未找到任何 Release")
		}
		rel = list[0]
	} else {
		if err := httpGetJSON(client, fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo), &rel); err != nil {
			return nil, fmt.Errorf("获取最新稳定版 Release 失败: %w", err)
		}
	}

	lsb := parseKVFile(systemLsbPath)
	localOS := lsb["CHROMEOS_RELEASE_VERSION"]
	localMS := lsb["CHROMEOS_RELEASE_CHROME_MILESTONE"]
	localTag := fmt.Sprintf("R%s-%s", localMS, localOS)

	var manifestURL string
	for _, asset := range rel.Assets {
		if asset.Name == "ota-manifest.json" {
			manifestURL = asset.BrowserDownloadURL
			break
		}
	}
	if manifestURL == "" {
		return &CheckResult{
			SourceUsed:     "github",
			SourceLabel:    "GitHub 官方源",
			LocalTag:       localTag,
			LocalOSVer:     localOS,
			RemoteTag:      rel.TagName,
			ReleaseURL:     rel.HTMLURL,
			PublishedAt:    rel.PublishedAt,
			HasOTAManifest: false,
		}, nil
	}

	var mf otaManifest
	if err := httpGetJSON(client, applyMirror(mirror, manifestURL), &mf); err != nil {
		return nil, fmt.Errorf("拉取 ota-manifest.json 失败: %w", err)
	}

	cmp := compareVersions(localOS, mf.OSVersion)
	return &CheckResult{
		SourceUsed:     "github",
		SourceLabel:    "GitHub 官方源",
		LocalTag:       localTag,
		LocalOSVer:     localOS,
		RemoteTag:      mf.Tag,
		RemoteOSVer:    mf.OSVersion,
		RemoteChrome:   mf.ChromeVersion,
		Channel:        mf.Channel,
		IsNewer:        cmp < 0,
		IsSame:         cmp == 0,
		KernelSizeMB:   mf.Kernel.Size / (1024 * 1024),
		RootfsSizeMB:   mf.Rootfs.CompressedSize / (1024 * 1024),
		PublishedAt:    mf.PublishedAt,
		ReleaseURL:     rel.HTMLURL,
		HasOTAManifest: true,
	}, nil
}

func (a *App) checkRemoteUpdate(cfg UserConfig) (*CheckResult, error) {
	if cfg.Channel != "BETA" {
		cfg.Channel = "STABLE"
	}
	switch cfg.Source {
	case "cnb":
		return a.checkFromCNB(cfg.Channel, cfg.CNBRepo)
	case "github":
		return a.checkFromGitHub(cfg.Channel, cfg.Mirror, cfg.Repo)
	default:
		res, cnbErr := a.checkFromCNB(cfg.Channel, cfg.CNBRepo)
		if cnbErr == nil {
			return res, nil
		}
		ghRes, ghErr := a.checkFromGitHub(cfg.Channel, cfg.Mirror, cfg.Repo)
		if ghErr == nil {
			return ghRes, nil
		}
		return nil, fmt.Errorf("CNB 国内源 (%v) 与 GitHub 官方源 (%v) 均连接失败", cnbErr, ghErr)
	}
}

func (a *App) broadcastTask() {
	a.mu.Lock()
	cp := a.task
	cp.Logs = append([]string(nil), a.task.Logs...)
	subs := make([]chan string, 0, len(a.subscribers))
	for ch := range a.subscribers {
		subs = append(subs, ch)
	}
	a.mu.Unlock()

	b, err := json.Marshal(cp)
	if err != nil {
		return
	}
	msg := string(b)
	for _, ch := range subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (a *App) appendLog(line string, replaceLast bool) {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return
	}
	a.mu.Lock()
	if replaceLast && len(a.task.Logs) > 0 {
		a.task.Logs[len(a.task.Logs)-1] = line
	} else {
		a.task.Logs = append(a.task.Logs, line)
		if len(a.task.Logs) > maxLogLines {
			a.task.Logs = a.task.Logs[len(a.task.Logs)-maxLogLines:]
		}
	}
	a.mu.Unlock()
}

var pctRe = regexp.MustCompile(`\b(\d{1,3})%`)

func (a *App) updateStageFromLine(taskType, line string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if taskType == "ota" {
		switch {
		case strings.Contains(line, "[1/5]"):
			a.task.Stage = "正在下载签名内核..."
			if a.task.Progress < 10 {
				a.task.Progress = 10
			}
		case strings.Contains(line, "[2/5]"):
			a.task.Stage = "正在下载 RootFS (zstd)..."
			if a.task.Progress < 20 {
				a.task.Progress = 20
			}
		case strings.Contains(line, "[3/5]"):
			a.task.Stage = "正在校验 SHA256 完整性..."
			if a.task.Progress < 68 {
				a.task.Progress = 68
			}
		case strings.Contains(line, "[4/5]"):
			a.task.Stage = "正在解压并写入备用槽位..."
			if a.task.Progress < 75 {
				a.task.Progress = 75
			}
		case strings.Contains(line, "[5/5]"):
			a.task.Stage = "正在配置安全试启动与防 OTA 锁..."
			if a.task.Progress < 96 {
				a.task.Progress = 96
			}
		}
		// 如果处于下载阶段，尝试解析 curl 百分比 (映射到 20% ~ 66%)
		if a.task.Progress >= 20 && a.task.Progress < 68 {
			if m := pctRe.FindStringSubmatch(line); len(m) == 2 {
				if p, err := strconv.Atoi(m[1]); err == nil && p >= 0 && p <= 100 {
					mapped := 20 + (p * 46 / 100)
					if mapped > a.task.Progress {
						a.task.Progress = mapped
					}
				}
			}
		}
	} else if taskType == "dlc" {
		if m := pctRe.FindStringSubmatch(line); len(m) == 2 {
			if p, err := strconv.Atoi(m[1]); err == nil && p >= 0 && p <= 100 {
				a.task.Progress = p
				a.task.Stage = fmt.Sprintf("正在下载安装 Linux DLC (%d%%)...", p)
			}
		}
	}
}

func scanLinesOrCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\n' || b == '\r' {
			return i + 1, data[:i+1], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (a *App) startCommandTask(taskType, title string, needsRebootOnSuccess bool, name string, args ...string) error {
	a.mu.Lock()
	if a.task.Status == "running" {
		a.mu.Unlock()
		return errors.New("当前已有任务正在执行，请等待完成")
	}
	taskID := fmt.Sprintf("%s-%d", taskType, time.Now().Unix())
	a.task = TaskSnapshot{
		ID:        taskID,
		Type:      taskType,
		Title:     title,
		Status:    "running",
		Stage:     "正在启动任务...",
		Progress:  3,
		StartedAt: time.Now().Format("2006-01-02 15:04:05"),
		Logs:      []string{fmt.Sprintf(">>> %s", title)},
	}
	a.mu.Unlock()
	a.broadcastTask()

	go func() {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), systemPathEnv, "TERM=dumb")
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw

		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			_ = pr.Close()
			a.mu.Lock()
			a.task.Status = "error"
			a.task.Stage = "启动命令失败"
			a.task.Error = err.Error()
			a.task.ExitCode = -1
			a.task.FinishedAt = time.Now().Format("2006-01-02 15:04:05")
			a.mu.Unlock()
			a.appendLog("错误: "+err.Error(), false)
			a.broadcastTask()
			return
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanner := bufio.NewScanner(pr)
			scanner.Buffer(make([]byte, 64*1024), 512*1024)
			scanner.Split(scanLinesOrCR)
			lastWasCR := false
			for scanner.Scan() {
				raw := scanner.Bytes()
				isCR := bytes.HasSuffix(raw, []byte{'\r'})
				line := strings.TrimSpace(string(raw))
				if line == "" {
					continue
				}
				a.updateStageFromLine(taskType, line)
				a.appendLog(line, lastWasCR && isCR)
				lastWasCR = isCR
				a.broadcastTask()
			}
		}()

		err := cmd.Wait()
		_ = pw.Close()
		wg.Wait()
		_ = pr.Close()

		a.mu.Lock()
		a.task.FinishedAt = time.Now().Format("2006-01-02 15:04:05")
		if err != nil {
			a.task.Status = "error"
			a.task.Stage = "执行失败，请查看下方日志"
			a.task.Error = err.Error()
			if ee, ok := err.(*exec.ExitError); ok {
				a.task.ExitCode = ee.ExitCode()
			} else {
				a.task.ExitCode = 1
			}
		} else {
			a.task.Status = "success"
			a.task.Progress = 100
			a.task.Stage = "执行完成"
			a.task.ExitCode = 0
			a.task.NeedsReboot = needsRebootOnSuccess
			// 刷新备用槽位缓存
			a.inactiveCache = make(map[string]string)
		}
		a.mu.Unlock()
		a.broadcastTask()
	}()

	return nil
}

// 安全中间件：校验 Host（防止 DNS Rebinding）并对所有 POST 请求校验 CSRF Token 与 Origin
func (a *App) securityWrap(next http.Handler) http.Handler {
	allowedHosts := map[string]bool{
		"127.0.0.1:" + a.listenPort: true,
		"localhost:" + a.listenPort: true,
	}
	allowedOrigins := map[string]bool{
		"http://127.0.0.1:" + a.listenPort: true,
		"http://localhost:" + a.listenPort: true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedHosts[r.Host] {
			http.Error(w, "Forbidden Host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if r.Method == http.MethodPost {
			if origin := r.Header.Get("Origin"); origin != "" && !allowedOrigins[origin] {
				http.Error(w, "Forbidden Origin", http.StatusForbidden)
				return
			}
			if r.Header.Get("X-CSRF-Token") != a.csrfToken {
				http.Error(w, "Invalid CSRF Token", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	subFS, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("加载内置前端资源失败: %v", err)
	}
	indexBytes, err := fs.ReadFile(subFS, "index.html")
	if err != nil {
		log.Fatalf("读取 index.html 失败: %v", err)
	}
	renderedIndex := bytes.ReplaceAll(indexBytes, []byte("__CSRF_TOKEN__"), []byte(a.csrfToken))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(renderedIndex)
			return
		}
		if r.URL.Path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
		} else if r.URL.Path == "/sw.js" {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
		}
		http.FileServer(http.FS(subFS)).ServeHTTP(w, r)
	})

	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		writeJSON(w, http.StatusOK, a.collectStatus(force))
	})

	mux.HandleFunc("/api/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		ch := make(chan string, 32)
		a.mu.Lock()
		a.subscribers[ch] = struct{}{}
		cp := a.task
		cp.Logs = append([]string(nil), a.task.Logs...)
		a.mu.Unlock()

		defer func() {
			a.mu.Lock()
			delete(a.subscribers, ch)
			a.mu.Unlock()
		}()

		if initBytes, err := json.Marshal(cp); err == nil {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", initBytes)
			flusher.Flush()
		}

		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-ch:
				_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
				flusher.Flush()
			case <-ticker.C:
				_, _ = fmt.Fprint(w, ": ping\n\n")
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Source  string `json:"source"`
			Channel string `json:"channel"`
			Mirror  string `json:"mirror"`
			Repo    string `json:"repo"`
			CNBRepo string `json:"cnb_repo"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		cfg := a.loadConfig()
		if req.Source == "auto" || req.Source == "cnb" || req.Source == "github" {
			cfg.Source = req.Source
		}
		if req.Channel == "STABLE" || req.Channel == "BETA" {
			cfg.Channel = req.Channel
		}
		cfg.Mirror = strings.TrimSpace(req.Mirror)
		if strings.TrimSpace(req.Repo) != "" {
			cfg.Repo = strings.TrimSpace(req.Repo)
		}
		if strings.TrimSpace(req.CNBRepo) != "" {
			cfg.CNBRepo = strings.TrimSpace(req.CNBRepo)
		}
		a.saveConfig(cfg)

		res, err := a.checkRemoteUpdate(cfg)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/api/install", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Source  string `json:"source"`
			Channel string `json:"channel"`
			Mirror  string `json:"mirror"`
			Repo    string `json:"repo"`
			CNBRepo string `json:"cnb_repo"`
			Tag     string `json:"tag"`
			Force   bool   `json:"force"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的请求体"})
			return
		}

		cfg := a.loadConfig()
		if req.Source == "auto" || req.Source == "cnb" || req.Source == "github" {
			cfg.Source = req.Source
		}
		if req.Channel == "STABLE" || req.Channel == "BETA" {
			cfg.Channel = req.Channel
		}
		cfg.Mirror = strings.TrimSpace(req.Mirror)
		if strings.TrimSpace(req.Repo) != "" {
			cfg.Repo = strings.TrimSpace(req.Repo)
		}
		if strings.TrimSpace(req.CNBRepo) != "" {
			cfg.CNBRepo = strings.TrimSpace(req.CNBRepo)
		}
		a.saveConfig(cfg)

		args := []string{"--yes", "--source", cfg.Source, "--cnb-repo", cfg.CNBRepo, "--repo", cfg.Repo}
		if cfg.Channel == "BETA" {
			args = append(args, "--beta")
		}
		if cfg.Mirror != "" {
			args = append(args, "--mirror", cfg.Mirror)
		}
		if strings.TrimSpace(req.Tag) != "" {
			args = append(args, "--tag", strings.TrimSpace(req.Tag))
		}
		if req.Force {
			args = append(args, "--force")
		}

		updaterBin := "/usr/sbin/mrbland-update"
		if _, err := os.Stat(updaterBin); err != nil {
			updaterBin = "/usr/local/bin/mrbland-update"
		}
		title := "执行平行更新（A/B 双槽位在线热更新）"
		if err := a.startCommandTask("ota", title, true, updaterBin, args...); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
	})

	mux.HandleFunc("/api/tools/install-dlc", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		dlcScript := "/usr/share/mrbland/install_linux_dlc.sh"
		if _, err := os.Stat(dlcScript); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先完成平行更新并重启进入新版 ChromeOS 后再使用一键安装 DLC"})
			return
		}
		err := a.startCommandTask("dlc", "安装 Linux 开发环境官方 DLC (termina-dlc)", false, "/bin/sh", dlcScript)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
	})

	mux.HandleFunc("/api/tools/fix-pin", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		// 非交互方式安全备份并重置 PinWeaver 缓存（前端已弹出警告确认）
		script := `
set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
CRED="/home/.shadow/low_entropy_creds"
if [ ! -e "$CRED" ]; then
  echo "未发现 $CRED，无需重置。"
  exit 0
fi
BAK="${CRED}.bak_$(date +%Y%m%d_%H%M%S)"
mv "$CRED" "$BAK"
sync
echo "已备份旧缓存至: $BAK"
initctl restart cryptohomed
sleep 2
initctl status cryptohomed
echo "PinWeaver 缓存重置完成，请重启或重新登录后测试设置 PIN 码。"
`
		if err := a.startCommandTask("pin", "重置 PinWeaver 缓存（修复 PIN 码内部错误）", true, "/bin/sh", "-c", script); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
	})

	mux.HandleFunc("/api/tools/switch-slot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		st := a.collectStatus(false)
		if !st.IsEMMC {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅在内部 eMMC 上支持切换 A/B 槽位"})
			return
		}
		curKern, tgtKern, tgtSlot := 2, 4, "B"
		if st.ActiveSlot == "B" {
			curKern, tgtKern, tgtSlot = 4, 2, "A"
		}
		script := fmt.Sprintf(`
set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
cgpt add -i %d -P 2 -T 0 -S 1 "%s"
cgpt add -i %d -P 3 -T 1 -S 1 "%s"
sync
echo "已将下次启动槽位切换为槽位 %s (%sp%d)，重启后生效："
cgpt show "%s" -i 2
cgpt show "%s" -i 4
`, curKern, st.EMMCDev, tgtKern, st.EMMCDev, tgtSlot, st.EMMCDev, tgtKern, st.EMMCDev, st.EMMCDev)
		if err := a.startCommandTask("switch", fmt.Sprintf("切换下次启动至槽位 %s", tgtSlot), true, "/bin/sh", "-c", script); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
	})

	mux.HandleFunc("/api/tools/scroll-devices", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			rules := a.getScrollRules()
			writeJSON(w, http.StatusOK, map[string]any{
				"devices": a.scrollMgr.ListDevices(rules),
			})
		case http.MethodPost:
			var req struct {
				Key     string `json:"key"`
				Name    string `json:"name"`
				InvertV bool   `json:"invert_v"`
				InvertH bool   `json:"invert_h"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的请求体"})
				return
			}
			key := strings.ToLower(strings.TrimSpace(req.Key))
			if !regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{4}$`).MatchString(key) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的设备 VID:PID 标识"})
				return
			}

			a.cfgMu.Lock()
			cfg := a.loadConfigLocked()
			if cfg.ScrollRules == nil {
				cfg.ScrollRules = make(map[string]ScrollRule)
			}
			if !req.InvertV && !req.InvertH {
				delete(cfg.ScrollRules, key)
			} else {
				cfg.ScrollRules[key] = ScrollRule{
					Name:    strings.TrimSpace(req.Name),
					InvertV: req.InvertV,
					InvertH: req.InvertH,
				}
			}
			a.saveConfigLocked(cfg)
			rules := make(map[string]ScrollRule, len(cfg.ScrollRules))
			for k, v := range cfg.ScrollRules {
				rules[k] = v
			}
			a.cfgMu.Unlock()

			a.scrollMgr.Reconcile(rules)
			writeJSON(w, http.StatusOK, map[string]any{
				"devices": a.scrollMgr.ListDevices(rules),
			})
		default:
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/tools/reboot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "rebooting"})
		go func() {
			time.Sleep(1 * time.Second)
			_, _ = runCmdOutput(5*time.Second, "/bin/sh", "-c", "sync && /sbin/reboot")
		}()
	})

	return a.securityWrap(mux)
}

func main() {
	listen := flag.String("listen", defaultListen, "仅限本机回环监听地址")
	flag.Parse()

	host, _, err := net.SplitHostPort(*listen)
	if err != nil || (host != "127.0.0.1" && host != "::1" && host != "localhost") {
		log.Fatalf("安全限制：仅允许监听本机回环地址 (127.0.0.1 / localhost)，收到: %s", *listen)
	}

	app := newApp(*listen)
	app.scrollMgr.Reconcile(app.getScrollRules())
	app.scrollMgr.StartWatcher(app.getScrollRules)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("收到退出信号，正在关闭服务并释放外设滚轮代理...")
		app.scrollMgr.CloseAll()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	log.Printf("mrbland 平行更新服务已启动: http://%s", *listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		app.scrollMgr.CloseAll()
		log.Fatalf("服务启动失败: %v", err)
	}
}
