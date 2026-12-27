//go:build !windows || !amd64

package export

import (
	"context"
	"errors"
)

func WebView2Version() (string, error) {
	return "", errors.New("本版WebView2打印模块仅支持Windows x64")
}
func printWebView2(context.Context, workerRequest, string, func(string)) (htmlPrintStats, error) {
	return htmlPrintStats{}, errors.New("本版WebView2打印模块仅支持Windows x64")
}

func fillPlatformFailureRecord(*ExportFailureRecord, error) bool {
	return false
}
