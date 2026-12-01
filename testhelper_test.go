package main

import (
	"os"
	"testing"
)

// readInfoFile 读仓库根的 info.json（测试用；不改文件）。
func readInfoFile(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("info.json")
	if err != nil {
		t.Fatalf("读 info.json: %v", err)
	}
	return data
}
