package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=12.0
#cgo LDFLAGS: -framework Foundation -framework SoundAnalysis -framework CoreMedia
#include <stdlib.h>
int vocalSpans(const char *path, float **out);
*/
import "C"

import "unsafe"

type span struct{ Start, End, Level float64 }

// detectVocals asks macOS' on-device sound classifier where people sing, rap or speak.
func detectVocals(path string) []span {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var out *C.float
	n := int(C.vocalSpans(p, &out))
	if n <= 0 {
		return nil
	}
	defer C.free(unsafe.Pointer(out))
	raw := unsafe.Slice((*float32)(unsafe.Pointer(out)), n*3)
	spans := make([]span, n)
	for i := range spans {
		spans[i] = span{float64(raw[i*3]), float64(raw[i*3+1]), float64(raw[i*3+2])}
	}
	return spans
}
