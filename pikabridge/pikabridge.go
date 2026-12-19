package main

/*
#include <stdlib.h>

// 事件回调函数指针类型: Go->Swift 通知
typedef void (*pika_event_cb)(const char* message);

// cgo 不能直接调用函数指针变量, 用 static 包装
static inline void call_event_cb(pika_event_cb cb, const char* msg) {
	if (cb) cb(msg);
}
*/
import "C"
import (
	"sync"
	"unsafe"

	"pikapika/pikapika"
	"pikapika/pikapika/config"
)

// PikaInit 初始化数据目录与全部数据库/后台服务, 等价于桌面端 init()
//
//export PikaInit
func PikaInit(dir *C.char) {
	config.InitApplication(C.GoString(dir))
}

// PikaAppHomeDir 返回数据根目录 (等价 dataLocal 通道)
//
//export PikaAppHomeDir
func PikaAppHomeDir() *C.char {
	return C.CString(pikapika.AppHomeDir())
}

// PikaFlatInvoke 平铺调用入口, 对应 MethodChannel "flatInvoke"
// 返回 malloc 的 C 字符串, 调用方负责 PikaFreeString 释放; 出错返回 nil 并设置 PikaLastError
//
//export PikaFlatInvoke
func PikaFlatInvoke(method *C.char, params *C.char) *C.char {
	res, err := pikapika.FlatInvoke(C.GoString(method), C.GoString(params))
	if err != nil {
		lastErrMu.Lock()
		if lastErr != nil {
			C.free(unsafe.Pointer(lastErr))
		}
		lastErr = C.CString(err.Error())
		lastErrMu.Unlock()
		return nil
	}
	return C.CString(res)
}

var lastErr *C.char
var lastErrMu sync.Mutex

// PikaLastError 取最近一次错误信息
//
//export PikaLastError
func PikaLastError() *C.char {
	lastErrMu.Lock()
	defer lastErrMu.Unlock()
	if lastErr == nil {
		return nil
	}
	// 返回副本, 所有权移交调用方 (PikaFreeString);
	// lastErr 本身由 Go 侧持有, 下次出错时安全覆盖, 避免双重释放
	return C.CString(C.GoString(lastErr))
}

// PikaFreeString 释放 PikaFlatInvoke/PikaAppHomeDir/PikaLastError 返回的字符串
//
//export PikaFreeString
func PikaFreeString(s *C.char) {
	if s != nil {
		C.free(unsafe.Pointer(s))
	}
}

//export goEventBridge
func goEventBridge() {}

// PikaSetEventCallback 注册事件回调, 对应 EventChannel "flatEvent"
//
//export PikaSetEventCallback
func PikaSetEventCallback(cb C.pika_event_cb) {
	pikapika.SetEventNotify(func(message string) {
		cs := C.CString(message)
		C.call_event_cb(cb, cs)
		C.free(unsafe.Pointer(cs))
	})
}

func main() {}
