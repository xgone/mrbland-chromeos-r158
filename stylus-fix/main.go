package main

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	targetVendor  = "27C6"
	targetProduct = "0EDC"

	// Goodix GT7375P (mrbland AUO B101UAN08.3 1200x1920 面板) 实测真实坐标量程
	absXMin  int32 = 0
	absXMax  int32 = 12000
	absXRes  int32 = 88
	absYMin  int32 = 0
	absYMax  int32 = 19200
	absYRes  int32 = 88
	pressMax int32 = 4095
	tiltMin  int32 = -9000
	tiltMax  int32 = 9000
	tiltRes  int32 = 5730

	// Linux input 常量
	busI2C     uint16 = 0x18
	evSyn      uint16 = 0x00
	evKey      uint16 = 0x01
	evAbs      uint16 = 0x03
	synReport  uint16 = 0x00
	absX       uint16 = 0x00
	absY       uint16 = 0x01
	absPress   uint16 = 0x18
	absTiltX   uint16 = 0x1a
	absTiltY   uint16 = 0x1b
	btnToolPen int    = 0x140
	btnToolRub int    = 0x141
	btnTouch   int    = 0x14a
	btnStylus  int    = 0x14b
	btnStylus2 int    = 0x14c

	inputPropDirect int = 0x01

	// Linux uinput / evdev ioctl 编号 (linux/arm64)
	eviocGrab    uintptr = 0x40044590
	uiDevCreate  uintptr = 0x5501
	uiDevDestroy uintptr = 0x5502
	uiDevSetup   uintptr = 0x405c5503
	uiAbsSetup   uintptr = 0x401c5504
	uiSetEvbit   uintptr = 0x40045564
	uiSetKeybit  uintptr = 0x40045565
	uiSetAbsbit  uintptr = 0x40045567
	uiSetPropbit uintptr = 0x4004556e

	stylusReportID byte = 0x08
)

type inputID struct {
	Bustype uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputSetup struct {
	ID           inputID
	Name         [80]byte
	FfEffectsMax uint32
}

type inputAbsinfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type uinputAbsSetup struct {
	Code    uint16
	Pad     uint16
	Absinfo inputAbsinfo
}

type inputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

func ioctl(fd uintptr, req uintptr, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	if errno != 0 {
		return errno
	}
	return nil
}

// findGoodixDevice 在 sysfs 中查找 gt7375p (27C6:0EDC) 的 hidraw 与主 Stylus event 节点
func findGoodixDevice() (hidrawPath string, stylusEventPath string, ok bool) {
	pattern := fmt.Sprintf("/sys/bus/hid/devices/*:%s:%s.*", targetVendor, targetProduct)
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return "", "", false
	}

	for _, devDir := range matches {
		// 查找 hidrawN
		hrNodes, _ := filepath.Glob(filepath.Join(devDir, "hidraw", "hidraw*"))
		if len(hrNodes) == 0 {
			continue
		}
		hrPath := filepath.Join("/dev", filepath.Base(hrNodes[0]))

		// 查找带 ABS_X/ABS_Y 的 Stylus input event 节点（排除 Touchscreen 和仅含 ABS_MISC 的次节点）
		evNodes, _ := filepath.Glob(filepath.Join(devDir, "input", "input*", "event*"))
		evPath := ""
		for _, evDir := range evNodes {
			inputDir := filepath.Dir(evDir)
			nameBytes, err := os.ReadFile(filepath.Join(inputDir, "name"))
			if err != nil {
				continue
			}
			name := strings.TrimSpace(string(nameBytes))
			if !strings.Contains(name, "Stylus") {
				continue
			}
			absBytes, err := os.ReadFile(filepath.Join(inputDir, "capabilities", "abs"))
			if err != nil {
				continue
			}
			fields := strings.Fields(strings.TrimSpace(string(absBytes)))
			if len(fields) == 0 {
				continue
			}
			lowWord, err := strconv.ParseUint(fields[len(fields)-1], 16, 64)
			if err != nil {
				continue
			}
			// 位 0 (ABS_X) 与位 1 (ABS_Y) 必须同时存在
			if (lowWord & 0x3) == 0x3 {
				evPath = filepath.Join("/dev", "input", filepath.Base(evDir))
				break
			}
		}

		if evPath != "" {
			return hrPath, evPath, true
		}
	}
	return "", "", false
}

// createVirtualStylus 通过 /dev/uinput 创建修正后坐标范围的虚拟压感笔节点
func createVirtualStylus() (*os.File, error) {
	ufile, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 /dev/uinput 失败: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = ufile.Close()
		}
	}()

	fd := ufile.Fd()

	// 启用事件类型：SYN / KEY / ABS，并声明为直接屏幕设备 (INPUT_PROP_DIRECT)
	for _, ev := range []uintptr{uintptr(evSyn), uintptr(evKey), uintptr(evAbs)} {
		if err := ioctl(fd, uiSetEvbit, ev); err != nil {
			return nil, fmt.Errorf("UI_SET_EVBIT(%d) 失败: %w", ev, err)
		}
	}
	if err := ioctl(fd, uiSetPropbit, uintptr(inputPropDirect)); err != nil {
		return nil, fmt.Errorf("UI_SET_PROPBIT(INPUT_PROP_DIRECT) 失败: %w", err)
	}

	// 注册压感笔按键
	for _, key := range []int{btnToolPen, btnToolRub, btnTouch, btnStylus, btnStylus2} {
		if err := ioctl(fd, uiSetKeybit, uintptr(key)); err != nil {
			return nil, fmt.Errorf("UI_SET_KEYBIT(0x%x) 失败: %w", key, err)
		}
	}

	// 注册并配置全部 ABS 轴
	absAxes := []uinputAbsSetup{
		{Code: absX, Absinfo: inputAbsinfo{Minimum: absXMin, Maximum: absXMax, Resolution: absXRes}},
		{Code: absY, Absinfo: inputAbsinfo{Minimum: absYMin, Maximum: absYMax, Resolution: absYRes}},
		{Code: absPress, Absinfo: inputAbsinfo{Minimum: 0, Maximum: pressMax, Resolution: 0}},
		{Code: absTiltX, Absinfo: inputAbsinfo{Minimum: tiltMin, Maximum: tiltMax, Resolution: tiltRes}},
		{Code: absTiltY, Absinfo: inputAbsinfo{Minimum: tiltMin, Maximum: tiltMax, Resolution: tiltRes}},
	}
	for _, ax := range absAxes {
		if err := ioctl(fd, uiSetAbsbit, uintptr(ax.Code)); err != nil {
			return nil, fmt.Errorf("UI_SET_ABSBIT(0x%x) 失败: %w", ax.Code, err)
		}
		if err := ioctl(fd, uiAbsSetup, uintptr(unsafe.Pointer(&ax))); err != nil {
			return nil, fmt.Errorf("UI_ABS_SETUP(0x%x) 失败: %w", ax.Code, err)
		}
	}

	// 配置设备信息：使用 BUS_I2C (0x18) 以便 ChromeOS 识别为内置内部压感笔，保留防误触与屏幕旋转联动
	var setup uinputSetup
	setup.ID = inputID{
		Bustype: busI2C,
		Vendor:  0x27c6,
		Product: 0x0edc,
		Version: 0x0101,
	}
	copy(setup.Name[:], "mrbland gt7375p Stylus")

	if err := ioctl(fd, uiDevSetup, uintptr(unsafe.Pointer(&setup))); err != nil {
		return nil, fmt.Errorf("UI_DEV_SETUP 失败: %w", err)
	}
	if err := ioctl(fd, uiDevCreate, 0); err != nil {
		return nil, fmt.Errorf("UI_DEV_CREATE 失败: %w", err)
	}

	cleanup = false
	return ufile, nil
}

func emitEvents(ufile *os.File, events []inputEvent) error {
	if len(events) == 0 {
		return nil
	}
	buf := make([]byte, len(events)*int(unsafe.Sizeof(inputEvent{})))
	for i, ev := range events {
		off := i * 24
		// Sec/Usec 置 0，由内核打统一单调时钟戳
		binary.LittleEndian.PutUint16(buf[off+16:off+18], ev.Type)
		binary.LittleEndian.PutUint16(buf[off+18:off+20], ev.Code)
		binary.LittleEndian.PutUint32(buf[off+20:off+24], uint32(ev.Value))
	}
	_, err := ufile.Write(buf)
	return err
}

func clamp(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func btoi(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

// runBridge 独占抓取原残缺 Stylus 节点，并将 hidraw 原始 Report ID 8 完整转发至虚拟设备
func runBridge(stopCh <-chan struct{}, hrPath, evPath string) error {
	evFile, err := os.OpenFile(evPath, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("打开原始节点 %s 失败: %w", evPath, err)
	}
	defer evFile.Close()

	if err := ioctl(evFile.Fd(), eviocGrab, 1); err != nil {
		return fmt.Errorf("EVIOCGRAB %s 失败: %w", evPath, err)
	}
	defer func() {
		_ = ioctl(evFile.Fd(), eviocGrab, 0)
	}()

	// 后台持续排空原始 evdev 缓冲，防止内核事件队列阻塞
	go func() {
		discard := make([]byte, 24*16)
		for {
			if _, err := evFile.Read(discard); err != nil {
				return
			}
		}
	}()

	hrFile, err := os.OpenFile(hrPath, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("打开 %s 失败: %w", hrPath, err)
	}
	defer hrFile.Close()

	ufile, err := createVirtualStylus()
	if err != nil {
		return err
	}
	defer func() {
		_ = ioctl(ufile.Fd(), uiDevDestroy, 0)
		_ = ufile.Close()
	}()

	log.Printf("压感笔坐标修正桥接已启动: hidraw=%s, grabbed=%s, 量程=(%d..%d x %d..%d)",
		hrPath, evPath, absXMin, absXMax, absYMin, absYMax)

	// 退出信号到来时关闭 hidraw，解除阻塞 Read
	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-stopCh:
			_ = hrFile.Close()
		case <-doneCh:
		}
	}()

	buf := make([]byte, 64)
	wasInRange := false
	lastPen := false
	lastRubber := false
	lastTouch := false
	lastStylus := false
	lastStylus2 := false

	for {
		n, err := hrFile.Read(buf)
		if err != nil {
			select {
			case <-stopCh:
				return nil
			default:
				return fmt.Errorf("读取 %s 失败: %w", hrPath, err)
			}
		}
		if n < 13 || buf[0] != stylusReportID {
			continue
		}

		flags := buf[1]
		tip := (flags & 0x01) != 0
		barrel := (flags & 0x02) != 0
		invert := (flags & 0x04) != 0
		eraser := (flags & 0x08) != 0
		barrel2 := (flags & 0x10) != 0
		inRange := (flags & 0x20) != 0

		if !inRange {
			if !wasInRange {
				continue
			}
			var out []inputEvent
			if lastTouch {
				out = append(out, inputEvent{Type: evKey, Code: uint16(btnTouch), Value: 0})
			}
			if lastStylus {
				out = append(out, inputEvent{Type: evKey, Code: uint16(btnStylus), Value: 0})
			}
			if lastStylus2 {
				out = append(out, inputEvent{Type: evKey, Code: uint16(btnStylus2), Value: 0})
			}
			if lastPen {
				out = append(out, inputEvent{Type: evKey, Code: uint16(btnToolPen), Value: 0})
			}
			if lastRubber {
				out = append(out, inputEvent{Type: evKey, Code: uint16(btnToolRub), Value: 0})
			}
			out = append(out,
				inputEvent{Type: evAbs, Code: absPress, Value: 0},
				inputEvent{Type: evSyn, Code: synReport, Value: 0},
			)
			if err := emitEvents(ufile, out); err != nil {
				return fmt.Errorf("写入抬笔归零事件失败: %w", err)
			}
			wasInRange = false
			lastPen, lastRubber, lastTouch, lastStylus, lastStylus2 = false, false, false, false, false
			continue
		}

		x := clamp(int32(binary.LittleEndian.Uint16(buf[3:5])), absXMin, absXMax)
		y := clamp(int32(binary.LittleEndian.Uint16(buf[5:7])), absYMin, absYMax)
		pressure := clamp(int32(binary.LittleEndian.Uint16(buf[7:9])), 0, pressMax)
		tiltX := clamp(int32(int16(binary.LittleEndian.Uint16(buf[9:11]))), tiltMin, tiltMax)
		tiltY := clamp(int32(int16(binary.LittleEndian.Uint16(buf[11:13]))), tiltMin, tiltMax)

		isRubber := invert || eraser
		isPen := !isRubber
		isTouch := tip || eraser

		events := []inputEvent{
			{Type: evKey, Code: uint16(btnToolPen), Value: btoi(isPen)},
			{Type: evKey, Code: uint16(btnToolRub), Value: btoi(isRubber)},
			{Type: evKey, Code: uint16(btnTouch), Value: btoi(isTouch)},
			{Type: evKey, Code: uint16(btnStylus), Value: btoi(barrel)},
			{Type: evKey, Code: uint16(btnStylus2), Value: btoi(barrel2)},
			{Type: evAbs, Code: absX, Value: x},
			{Type: evAbs, Code: absY, Value: y},
			{Type: evAbs, Code: absPress, Value: pressure},
			{Type: evAbs, Code: absTiltX, Value: tiltX},
			{Type: evAbs, Code: absTiltY, Value: tiltY},
			{Type: evSyn, Code: synReport, Value: 0},
		}
		if err := emitEvents(ufile, events); err != nil {
			return fmt.Errorf("写入 uinput 事件失败: %w", err)
		}

		wasInRange = true
		lastPen = isPen
		lastRubber = isRubber
		lastTouch = isTouch
		lastStylus = barrel
		lastStylus2 = barrel2
	}
}

func main() {
	log.SetFlags(log.LstdFlags)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	stopCh := make(chan struct{})
	go func() {
		<-sigCh
		close(stopCh)
	}()

	for {
		select {
		case <-stopCh:
			return
		default:
		}

		hrPath, evPath, ok := findGoodixDevice()
		if !ok {
			time.Sleep(time.Second)
			continue
		}

		if err := runBridge(stopCh, hrPath, evPath); err != nil {
			log.Printf("桥接中断 (%v)，1 秒后重试...", err)
			select {
			case <-stopCh:
				return
			case <-time.After(time.Second):
			}
		} else {
			return
		}
	}
}
