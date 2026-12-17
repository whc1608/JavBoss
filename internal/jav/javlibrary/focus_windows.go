//go:build windows

package javlibrary

import (
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"javboss/internal/common/logging"
)

// The Edge DevTools prompt that asks the operator to allow debugging does not
// raise the Edge window, so a background browser leaves the request invisible
// until it times out. Bringing the window forward before dialling makes the
// prompt reachable.

const (
	gwOwner      = 4
	swRestore    = 9
	waActive     = 1
	wmActivate   = 0x0006
	wmNCActivate = 0x0086
)

var (
	focusUser32   = windows.NewLazySystemDLL("user32.dll")
	focusKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procAttachThreadInput      = focusUser32.NewProc("AttachThreadInput")
	procBringWindowToTop       = focusUser32.NewProc("BringWindowToTop")
	procEnumWindows            = focusUser32.NewProc("EnumWindows")
	procGetForegroundWindow    = focusUser32.NewProc("GetForegroundWindow")
	procGetWindow              = focusUser32.NewProc("GetWindow")
	procGetWindowTextLength    = focusUser32.NewProc("GetWindowTextLengthW")
	procGetWindowThreadProcess = focusUser32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible        = focusUser32.NewProc("IsWindowVisible")
	procSendMessage            = focusUser32.NewProc("SendMessageW")
	procSetActiveWindow        = focusUser32.NewProc("SetActiveWindow")
	procSetFocus               = focusUser32.NewProc("SetFocus")
	procSetForegroundWindow    = focusUser32.NewProc("SetForegroundWindow")
	procShowWindow             = focusUser32.NewProc("ShowWindow")
	procGetCurrentThreadID     = focusKernel32.NewProc("GetCurrentThreadId")

	enumWindowsCallback = windows.NewCallback(enumEdgeWindow)
)

type edgeWindowSearch struct {
	found       windows.Handle
	foundTitled windows.Handle
}

func enumEdgeWindow(hwnd windows.Handle, lparam uintptr) uintptr {
	state := (*edgeWindowSearch)(unsafe.Pointer(lparam))
	if state == nil {
		return 0
	}
	visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	if visible == 0 {
		return 1
	}
	owner, _, _ := procGetWindow.Call(uintptr(hwnd), gwOwner)
	if owner != 0 {
		return 1
	}
	pid := windowPID(hwnd)
	if !processIsEdge(pid) {
		return 1
	}
	if state.found == 0 {
		state.found = hwnd
	}
	titleLen, _, _ := procGetWindowTextLength.Call(uintptr(hwnd))
	if titleLen > 0 {
		state.foundTitled = hwnd
		return 0
	}
	return 1
}

func windowPID(hwnd windows.Handle) uint32 {
	var pid uint32
	procGetWindowThreadProcess.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	return pid
}

func processIsEdge(pid uint32) bool {
	if pid == 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return false
	}
	return strings.EqualFold(shortProcessName(windows.UTF16ToString(buffer[:size])), "msedge.exe")
}

func shortProcessName(fullPath string) string {
	if index := strings.LastIndexAny(fullPath, `\/`); index >= 0 {
		return fullPath[index+1:]
	}
	return fullPath
}

// activateBrowserWindow brings the Edge window forward so the DevTools
// permission prompt is visible.
func activateBrowserWindow() bool {
	state := edgeWindowSearch{}
	procEnumWindows.Call(enumWindowsCallback, uintptr(unsafe.Pointer(&state)))
	// The callback runs synchronously inside EnumWindows, but keeping the state
	// alive is what tells vet the pointer stays valid for that duration.
	runtime.KeepAlive(&state)

	hwnd := state.foundTitled
	if hwnd == 0 {
		hwnd = state.found
	}
	if hwnd == 0 {
		return false
	}
	ok := bringToForeground(hwnd)
	logging.Info("javlibrary: Edge window activation requested, accepted=%v", ok)
	return ok
}

func bringToForeground(hwnd windows.Handle) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	procShowWindow.Call(uintptr(hwnd), swRestore)

	currentThread := currentThreadID()
	foregroundThread := windowThreadID(foregroundWindow())
	targetThread := windowThreadID(hwnd)

	attachedForeground := attachInput(currentThread, foregroundThread, true)
	attachedTarget := attachInput(currentThread, targetThread, true)
	defer func() {
		if attachedTarget {
			attachInput(currentThread, targetThread, false)
		}
		if attachedForeground {
			attachInput(currentThread, foregroundThread, false)
		}
	}()

	procBringWindowToTop.Call(uintptr(hwnd))
	procSetActiveWindow.Call(uintptr(hwnd))
	procSetFocus.Call(uintptr(hwnd))
	ret, _, _ := procSetForegroundWindow.Call(uintptr(hwnd))
	procSendMessage.Call(uintptr(hwnd), wmNCActivate, 1, 0)
	procSendMessage.Call(uintptr(hwnd), wmActivate, waActive, 0)
	return ret != 0 || foregroundWindow() == hwnd
}

func windowThreadID(hwnd windows.Handle) uint32 {
	threadID, _, _ := procGetWindowThreadProcess.Call(uintptr(hwnd), 0)
	return uint32(threadID)
}

func foregroundWindow() windows.Handle {
	hwnd, _, _ := procGetForegroundWindow.Call()
	return windows.Handle(hwnd)
}

func currentThreadID() uint32 {
	threadID, _, _ := procGetCurrentThreadID.Call()
	return uint32(threadID)
}

func attachInput(source, target uint32, attach bool) bool {
	if source == 0 || target == 0 || source == target {
		return false
	}
	flag := uintptr(0)
	if attach {
		flag = 1
	}
	ret, _, _ := procAttachThreadInput.Call(uintptr(source), uintptr(target), flag)
	return ret != 0
}
