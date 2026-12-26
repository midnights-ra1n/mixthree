package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const sampleRate = 44100

var audioExts = map[string]bool{".mp3": true, ".m4a": true, ".aac": true, ".flac": true, ".wav": true, ".aif": true, ".aiff": true, ".caf": true}

// decode returns interleaved 16-bit stereo at 44.1 kHz, using the converter shipped with macOS.
func decode(path string) ([]int16, error) {
	dir, err := os.MkdirTemp("", "mixthree")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "a.wav")
	abs, err := filepath.Abs(path) // an absolute path can never be read as an option
	if err != nil {
		return nil, err
	}
	if msg, err := exec.Command("/usr/bin/afconvert", "-f", "WAVE", "-d", "LEI16@44100", "-c", "2", abs, out).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("lecture impossible : %s", strings.TrimSpace(string(msg)))
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	return wavData(b)
}

func wavData(b []byte) ([]int16, error) {
	for p := 12; p+8 <= len(b); {
		size := int(binary.LittleEndian.Uint32(b[p+4:]))
		if string(b[p:p+4]) == "data" {
			d := b[p+8 : min(p+8+size, len(b))]
			pcm := make([]int16, len(d)/4*2)
			for i := range pcm {
				pcm[i] = int16(binary.LittleEndian.Uint16(d[i*2:]))
			}
			return pcm, nil
		}
		p += 8 + size + size&1
	}
	return nil, errors.New("fichier audio sans données")
}
