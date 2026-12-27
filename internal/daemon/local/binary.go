package local

import (
	"os"
	"time"
)

type fileStamp struct {
	modified time.Time
	size     int64
}

func runningBinary() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

func stampOf(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{modified: info.ModTime(), size: info.Size()}
}
