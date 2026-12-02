package main

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	scrollProxyPrefix = "mrbland-scroll-proxy "
	stylusFixName     = "mrbland gt7375p Stylus"

	evSyn uint16 = 0x00
	evKey uint16 = 0x01
	evRel uint16 = 0x02
	evMsc uint16 = 0x04

	relX           uint16 = 0x00
	relY           uint16 = 0x01
	relHWheel      uint16 = 0x06
	relWheel       uint16 = 0x08
	relWheelHiRes  uint16 = 0x0b
	relHWheelHiRes uint16 = 0x0c

	eviocGrab    uintptr = 0x40044590
	uiDevCreate  uintptr = 0x5501
	uiDevDestroy uintptr = 0x5502
	uiDevSetup   uintptr = 0x405c5503
	uiSetEvbit   uintptr = 0x40045564
	uiSetKeybit  uintptr = 0x40045565
	uiSetRelbit  uintptr = 0x40045566
	uiSetMscbit  uintptr = 0x40045568
)

// ScrollRule 保存单个外接鼠标或触控板（按 vid:pid）的滚轮翻转策略
type ScrollRule struct {
	Name    string `json:"name,omitempty"`
	InvertV bool   `json:"invert_v"`
	InvertH bool   `json:"invert_h"`
}

// ScrollDeviceInfo 提供给前端展示与控制的外设状态摘要
type ScrollDeviceInfo struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Bus         string `json:"bus"`
	Connected   bool   `json:"connected"`
	EventPath   string `json:"event_path,omitempty"`
	ProxyActive bool   `json:"proxy_active"`
	InvertV     bool   `json:"invert_v"`
	InvertH     bool   `json:"invert_h"`
}

type wheelDevice struct {
	Key       string
	Name      string
	Bus       string
	EventPath string
	Bustype   uint16
	Vendor    uint16
	Product   uint16
	Version   uint16
	KeyBits   []int
	RelBits   []int
	MscBits   []int
}

type uinputInputID struct {
	Bustype uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputSetup struct {
	ID           uinputInputID
	Name         [80]byte
	FfEffectsMax uint32
}

type scrollProxy struct {
	key       string
	eventPath string
	invertV   atomic.Bool
	invertH   atomic.Bool

	evFile *os.File
	ufile  *os.File
	done   chan struct{}
}

func (p *scrollProxy) close() {
	if p.evFile != nil {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, p.evFile.Fd(), eviocGrab, 0)
		_ = p.evFile.Close()
	}
	if p.done != nil {
		<-p.done
	}
	if p.ufile != nil {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, p.ufile.Fd(), uiDevDestroy, 0)
		_ = p.ufile.Close()
	}
}

// ScrollManager 管理当前所有外接触控板/鼠标的滚轮翻转代理
type ScrollManager struct {
	mu      sync.Mutex
	proxies map[string]*scrollProxy // key: "vid:pid"
	stopCh  chan struct{}
}

func newScrollManager() *ScrollManager {
	return &ScrollManager{
		proxies: make(map[string]*scrollProxy),
		stopCh:  make(chan struct{}),
	}
}

func ioctlScroll(fd uintptr, req uintptr, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	if errno != 0 {
		return errno
	}
	return nil
}

// parseSysfsBitmap 解析 Linux sysfs 输入能力位图（ARM64 64位十六进制，高位字在前）
func parseSysfsBitmap(path string) []int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	fields := strings.Fields(strings.TrimSpace(string(raw)))
	if len(fields) == 0 {
		return nil
	}
	var bits []int
	for i := len(fields) - 1; i >= 0; i-- {
		wordIdx := len(fields) - 1 - i
		w, err := strconv.ParseUint(fields[i], 16, 64)
		if err != nil {
			continue
		}
		for b := 0; b < 64; b++ {
			if (w & (uint64(1) << uint(b))) != 0 {
				bits = append(bits, wordIdx*64+b)
			}
		}
	}
	return bits
}

func hasInt(slice []int, target int) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

func readHexUint16(path string) uint16 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 16, 16)
	if err != nil {
		return 0
	}
	return uint16(v)
}

func busLabel(bustype uint16) string {
	switch bustype {
	case 0x03:
		return "USB"
	case 0x05:
		return "蓝牙"
	case 0x18:
		return "I2C"
	default:
		return fmt.Sprintf("0x%04x", bustype)
	}
}

// scanWheelDevices 扫描当前已连接且具备 REL_X/Y 与滚轮能力的指针设备
func scanWheelDevices() []wheelDevice {
	eventDirs, err := filepath.Glob("/sys/class/input/event*")
	if err != nil {
		return nil
	}
	sort.Strings(eventDirs)

	var out []wheelDevice
	seen := make(map[string]bool)

	for _, evDir := range eventDirs {
		devDir := filepath.Join(evDir, "device")
		nameBytes, err := os.ReadFile(filepath.Join(devDir, "name"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(nameBytes))
		if name == "" || strings.HasPrefix(name, scrollProxyPrefix) || name == stylusFixName {
			continue
		}

		relBits := parseSysfsBitmap(filepath.Join(devDir, "capabilities", "rel"))
		if !hasInt(relBits, int(relX)) || !hasInt(relBits, int(relY)) {
			continue
		}
		hasWheel := hasInt(relBits, int(relWheel)) ||
			hasInt(relBits, int(relHWheel)) ||
			hasInt(relBits, int(relWheelHiRes)) ||
			hasInt(relBits, int(relHWheelHiRes))
		if !hasWheel {
			continue
		}

		bustype := readHexUint16(filepath.Join(devDir, "id", "bustype"))
		vendor := readHexUint16(filepath.Join(devDir, "id", "vendor"))
		product := readHexUint16(filepath.Join(devDir, "id", "product"))
		version := readHexUint16(filepath.Join(devDir, "id", "version"))
		if vendor == 0 && product == 0 {
			continue
		}

		key := fmt.Sprintf("%04x:%04x", vendor, product)
		if seen[key] {
			continue
		}
		seen[key] = true

		out = append(out, wheelDevice{
			Key:       key,
			Name:      name,
			Bus:       busLabel(bustype),
			EventPath: filepath.Join("/dev/input", filepath.Base(evDir)),
			Bustype:   bustype,
			Vendor:    vendor,
			Product:   product,
			Version:   version,
			KeyBits:   parseSysfsBitmap(filepath.Join(devDir, "capabilities", "key")),
			RelBits:   relBits,
			MscBits:   parseSysfsBitmap(filepath.Join(devDir, "capabilities", "msc")),
		})
	}
	return out
}

func startScrollProxy(dev wheelDevice, invertV, invertH bool, onExit func(key, evPath string)) (*scrollProxy, error) {
	evFile, err := os.OpenFile(dev.EventPath, os.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", dev.EventPath, err)
	}
	cleanupEv := true
	defer func() {
		if cleanupEv {
			_ = evFile.Close()
		}
	}()

	if err := ioctlScroll(evFile.Fd(), eviocGrab, 1); err != nil {
		return nil, fmt.Errorf("EVIOCGRAB %s 失败: %w", dev.EventPath, err)
	}

	ufile, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, evFile.Fd(), eviocGrab, 0)
		return nil, fmt.Errorf("打开 /dev/uinput 失败: %w", err)
	}
	cleanupU := true
	defer func() {
		if cleanupU {
			_ = ufile.Close()
			_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, evFile.Fd(), eviocGrab, 0)
		}
	}()

	ufd := ufile.Fd()
	if err := ioctlScroll(ufd, uiSetEvbit, uintptr(evSyn)); err != nil {
		return nil, fmt.Errorf("UI_SET_EVBIT(SYN) 失败: %w", err)
	}
	if len(dev.KeyBits) > 0 {
		if err := ioctlScroll(ufd, uiSetEvbit, uintptr(evKey)); err != nil {
			return nil, fmt.Errorf("UI_SET_EVBIT(KEY) 失败: %w", err)
		}
		for _, k := range dev.KeyBits {
			_ = ioctlScroll(ufd, uiSetKeybit, uintptr(k))
		}
	}
	if len(dev.RelBits) > 0 {
		if err := ioctlScroll(ufd, uiSetEvbit, uintptr(evRel)); err != nil {
			return nil, fmt.Errorf("UI_SET_EVBIT(REL) 失败: %w", err)
		}
		for _, r := range dev.RelBits {
			_ = ioctlScroll(ufd, uiSetRelbit, uintptr(r))
		}
	}
	if len(dev.MscBits) > 0 {
		if err := ioctlScroll(ufd, uiSetEvbit, uintptr(evMsc)); err != nil {
			return nil, fmt.Errorf("UI_SET_EVBIT(MSC) 失败: %w", err)
		}
		for _, m := range dev.MscBits {
			_ = ioctlScroll(ufd, uiSetMscbit, uintptr(m))
		}
	}

	var setup uinputSetup
	setup.ID = uinputInputID{
		Bustype: dev.Bustype,
		Vendor:  dev.Vendor,
		Product: dev.Product,
		Version: dev.Version + 1,
	}
	proxyName := scrollProxyPrefix + dev.Name
	if len(proxyName) > 79 {
		proxyName = proxyName[:79]
	}
	copy(setup.Name[:], proxyName)

	if err := ioctlScroll(ufd, uiDevSetup, uintptr(unsafe.Pointer(&setup))); err != nil {
		return nil, fmt.Errorf("UI_DEV_SETUP 失败: %w", err)
	}
	if err := ioctlScroll(ufd, uiDevCreate, 0); err != nil {
		return nil, fmt.Errorf("UI_DEV_CREATE 失败: %w", err)
	}

	p := &scrollProxy{
		key:       dev.Key,
		eventPath: dev.EventPath,
		evFile:    evFile,
		ufile:     ufile,
		done:      make(chan struct{}),
	}
	p.invertV.Store(invertV)
	p.invertH.Store(invertH)

	cleanupEv = false
	cleanupU = false

	go func() {
		defer close(p.done)
		buf := make([]byte, 24*32)
		for {
			n, err := evFile.Read(buf)
			if err != nil {
				break
			}
			valid := (n / 24) * 24
			if valid == 0 {
				continue
			}
			invV := p.invertV.Load()
			invH := p.invertH.Load()
			for off := 0; off < valid; off += 24 {
				// 时间戳置 0，交由内核打统一单调时钟戳
				for z := 0; z < 16; z++ {
					buf[off+z] = 0
				}
				evType := binary.LittleEndian.Uint16(buf[off+16 : off+18])
				if evType == evRel {
					evCode := binary.LittleEndian.Uint16(buf[off+18 : off+20])
					if (evCode == relWheel || evCode == relWheelHiRes) && invV {
						val := int32(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
						binary.LittleEndian.PutUint32(buf[off+20:off+24], uint32(-val))
					} else if (evCode == relHWheel || evCode == relHWheelHiRes) && invH {
						val := int32(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
						binary.LittleEndian.PutUint32(buf[off+20:off+24], uint32(-val))
					}
				}
			}
			if _, werr := ufile.Write(buf[:valid]); werr != nil {
				break
			}
		}
		if onExit != nil {
			_ = evFile.Close()
			onExit(p.key, p.eventPath)
		} else {
			_ = evFile.Close()
		}
	}()

	log.Printf("已启动滚轮翻转代理: %s (%s) [%s] 上下=%v 左右=%v", dev.Name, dev.Key, dev.EventPath, invertV, invertH)
	return p, nil
}

// Reconcile 根据当前保存的规则同步全部滚轮翻转代理状态
func (m *ScrollManager) Reconcile(rules map[string]ScrollRule) {
	devs := scanWheelDevices()
	devByKey := make(map[string]wheelDevice, len(devs))
	for _, d := range devs {
		devByKey[d.Key] = d
	}

	m.mu.Lock()
	var toClose []*scrollProxy
	for key, p := range m.proxies {
		r, hasRule := rules[key]
		d, connected := devByKey[key]
		if !hasRule || (!r.InvertV && !r.InvertH) || !connected || d.EventPath != p.eventPath {
			delete(m.proxies, key)
			toClose = append(toClose, p)
			continue
		}
		p.invertV.Store(r.InvertV)
		p.invertH.Store(r.InvertH)
	}
	m.mu.Unlock()

	for _, p := range toClose {
		log.Printf("停止滚轮翻转代理: %s (%s)", p.key, p.eventPath)
		p.close()
	}

	for key, r := range rules {
		if !r.InvertV && !r.InvertH {
			continue
		}
		d, connected := devByKey[key]
		if !connected {
			continue
		}
		m.mu.Lock()
		_, already := m.proxies[key]
		m.mu.Unlock()
		if already {
			continue
		}

		p, err := startScrollProxy(d, r.InvertV, r.InvertH, func(exitKey, exitEv string) {
			m.mu.Lock()
			cur, ok := m.proxies[exitKey]
			if ok && cur.eventPath == exitEv {
				delete(m.proxies, exitKey)
			}
			m.mu.Unlock()
			if ok && cur.eventPath == exitEv && cur.ufile != nil {
				_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, cur.ufile.Fd(), uiDevDestroy, 0)
				_ = cur.ufile.Close()
			}
		})
		if err != nil {
			log.Printf("启动滚轮翻转代理失败 (%s): %v", key, err)
			continue
		}
		m.mu.Lock()
		m.proxies[key] = p
		m.mu.Unlock()
	}
}

// StartWatcher 定期检查是否有启用翻转的蓝牙/USB 设备重连并自动接管
func (m *ScrollManager) StartWatcher(getRules func() map[string]ScrollRule) {
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-ticker.C:
				rules := getRules()
				needCheck := false
				for _, r := range rules {
					if r.InvertV || r.InvertH {
						needCheck = true
						break
					}
				}
				m.mu.Lock()
				hasActive := len(m.proxies) > 0
				m.mu.Unlock()
				if needCheck || hasActive {
					m.Reconcile(rules)
				}
			}
		}
	}()
}

// ListDevices 返回所有已检测到的外接滚轮设备及已保存但暂时离线的配置
func (m *ScrollManager) ListDevices(rules map[string]ScrollRule) []ScrollDeviceInfo {
	devs := scanWheelDevices()
	m.mu.Lock()
	activeKeys := make(map[string]bool, len(m.proxies))
	for k := range m.proxies {
		activeKeys[k] = true
	}
	m.mu.Unlock()

	seen := make(map[string]bool)
	var list []ScrollDeviceInfo
	for _, d := range devs {
		seen[d.Key] = true
		r := rules[d.Key]
		list = append(list, ScrollDeviceInfo{
			Key:         d.Key,
			Name:        d.Name,
			Bus:         d.Bus,
			Connected:   true,
			EventPath:   d.EventPath,
			ProxyActive: activeKeys[d.Key],
			InvertV:     r.InvertV,
			InvertH:     r.InvertH,
		})
	}
	for key, r := range rules {
		if seen[key] || (!r.InvertV && !r.InvertH) {
			continue
		}
		name := r.Name
		if name == "" {
			name = "离线外设 (" + key + ")"
		}
		list = append(list, ScrollDeviceInfo{
			Key:       key,
			Name:      name,
			Bus:       "离线",
			Connected: false,
			InvertV:   r.InvertV,
			InvertH:   r.InvertH,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Connected != list[j].Connected {
			return list[i].Connected
		}
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].Key < list[j].Key
	})
	return list
}

// CloseAll 释放所有独占抓握与虚拟设备
func (m *ScrollManager) CloseAll() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	var list []*scrollProxy
	for k, p := range m.proxies {
		delete(m.proxies, k)
		list = append(list, p)
	}
	m.mu.Unlock()
	for _, p := range list {
		p.close()
	}
}
