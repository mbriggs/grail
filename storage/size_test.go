package storage

import "testing"

func TestInlineFileSize(t *testing.T) {
	for size, want := range map[int64]string{
		-1 << 63: "-8 EB", -1152: "-1.13 KB", -1: "-1 Bytes",
		0: "0 Bytes", 1: "1 Byte", 1023: "1023 Bytes", 1024: "1 KB",
		1152: "1.13 KB", 1280: "1.25 KB", 12800: "12.5 KB", 12928: "12.6 KB",
		1048575: "1020 KB", 1048576: "1 MB", 1e9: "954 MB", 1<<50 - 1: "1020 TB",
		1<<60 - 1: "1020 PB", 1 << 60: "1 EB",
	} {
		if got := HumanSize(size); got != want {
			t.Errorf("%d: got %s, want %s", size, got, want)
		}
	}
}
