//go:build android && cgo

// lazandroid — ядро Laz внутри приложения Android (liblaz.so). Вызывает его local.laz.app.Core.
package main

/*
#include <jni.h>
#include <stdlib.h>

static const char* utf(JNIEnv* env, jstring s) { return (*env)->GetStringUTFChars(env, s, 0); }
static void freeUTF(JNIEnv* env, jstring s, const char* c) { (*env)->ReleaseStringUTFChars(env, s, c); }
static jbyteArray bytes(JNIEnv* env, void* p, int n) {
	jbyteArray a = (*env)->NewByteArray(env, n);
	if (a) (*env)->SetByteArrayRegion(env, a, 0, n, p);
	return a;
}
static int length(JNIEnv* env, jbyteArray a) { return (*env)->GetArrayLength(env, a); }
static void copy(JNIEnv* env, jbyteArray a, void* p, int n) { (*env)->GetByteArrayRegion(env, a, 0, n, p); }
*/
import "C"

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"laz/internal/engine"
	"laz/internal/ipc"
	"laz/internal/system"
	"laz/internal/xray"
)

var (
	mu     sync.Mutex
	core   *engine.Engine
	net    system.Android
	tun    *os.File
	failed = "ядро не запущено"
)

func text(env *C.JNIEnv, s C.jstring) string {
	c := C.utf(env, s)
	defer C.freeUTF(env, s, c)
	return C.GoString(c)
}

// Строки с эмодзи JNI кодирует по-своему, поэтому запросы и ответы передаём байтами.
func reply(env *C.JNIEnv, v ipc.Response) C.jbyteArray {
	b, _ := json.Marshal(v)
	return C.bytes(env, unsafe.Pointer(&b[0]), C.int(len(b)))
}

//export Java_local_laz_app_Core_start
func Java_local_laz_app_Core_start(env *C.JNIEnv, cls C.jclass, jdir, jxray, jversion C.jstring) {
	mu.Lock()
	defer mu.Unlock()
	if core != nil {
		return
	}
	dir, version := text(env, jdir), text(env, jversion)
	e, err := engine.New(engine.Config{
		StatePath: filepath.Join(dir, "state.json"),
		System:    &net,
		Runner:    xray.Runner{Dir: dir, Binary: text(env, jxray)},
		Tun:       true,
		TunFile:   func() *os.File { mu.Lock(); defer mu.Unlock(); return tun },
		ProbeURLs: []string{"https://www.gstatic.com/generate_204", "https://cp.cloudflare.com/generate_204"},
		GeoDir:    filepath.Join(dir, "geo"),
		GeoURL:    "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/",
		Version:   version,
	})
	if err != nil {
		failed = err.Error()
		return
	}
	core = e
	go func() {
		for range time.Tick(10 * time.Minute) {
			if s := e.Snapshot(); s.Phase == engine.On {
				if s.Settings.SubHours > 0 {
					_ = e.UpdateSubscriptions(context.Background(), time.Duration(s.Settings.SubHours)*time.Hour)
				}
				e.AutoGeoUpdate(context.Background())
			}
		}
	}()
}

//export Java_local_laz_app_Core_call
func Java_local_laz_app_Core_call(env *C.JNIEnv, cls C.jclass, request C.jbyteArray) C.jbyteArray {
	b := make([]byte, int(C.length(env, request))+1)
	C.copy(env, request, unsafe.Pointer(&b[0]), C.int(len(b)-1))
	mu.Lock()
	e, reason := core, failed
	mu.Unlock()
	var r ipc.Request
	if e == nil {
		return reply(env, ipc.Response{Error: reason})
	}
	if json.Unmarshal(b[:len(b)-1], &r) != nil {
		return reply(env, ipc.Response{Error: "непонятный запрос"})
	}
	return reply(env, ipc.Handle(context.Background(), e, r))
}

//export Java_local_laz_app_Core_network
func Java_local_laz_app_Core_network(env *C.JNIEnv, cls C.jclass, id C.jstring) {
	net.SetNetwork(text(env, id))
}

// Core_tun забирает туннель себе и закрывает прежний. -1 — закрыть.
//
//export Java_local_laz_app_Core_tun
func Java_local_laz_app_Core_tun(env *C.JNIEnv, cls C.jclass, fd C.jint) {
	mu.Lock()
	old := tun
	tun = nil
	if fd >= 0 {
		tun = os.NewFile(uintptr(fd), "tun")
	}
	mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func main() {}
