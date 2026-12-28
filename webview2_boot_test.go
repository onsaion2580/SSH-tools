package main

import (
	"errors"
	"strings"
	"testing"
)

func TestEnsureWebView2AlreadyInstalled(t *testing.T) {
	asked, installed := 0, 0
	ok := ensureWebView2Flow(
		func() bool { return true },
		func() error { installed++; return nil },
		func(string) bool { asked++; return true },
	)
	if !ok || asked != 0 || installed != 0 {
		t.Fatalf("已安装时不应弹窗或安装: ok=%v asked=%d installed=%d", ok, asked, installed)
	}
}

func TestEnsureWebView2CancelExitsWithoutInstall(t *testing.T) {
	installed := 0
	ok := ensureWebView2Flow(
		func() bool { return false },
		func() error { installed++; return nil },
		func(text string) bool {
			if !strings.Contains(text, "缺少 WebView2") {
				t.Fatalf("提示文案不符合预期: %s", text)
			}
			return false // 用户点取消
		},
	)
	if ok || installed != 0 {
		t.Fatalf("点取消应直接返回 false 且不触发安装: ok=%v installed=%d", ok, installed)
	}
}

func TestEnsureWebView2ConfirmAutoInstallsAndProceeds(t *testing.T) {
	installed, present := 0, false
	ok := ensureWebView2Flow(
		func() bool { return present },
		func() error { installed++; present = true; return nil },
		func(string) bool { return true },
	)
	if !ok || installed != 1 {
		t.Fatalf("确认后应自动安装并放行启动: ok=%v installed=%d", ok, installed)
	}
}

func TestEnsureWebView2RetryAndCancelBranches(t *testing.T) {
	// 第一次安装失败，用户点重试，第二次成功
	present := false
	installCalls := 0
	askTexts := []string{}
	ok := ensureWebView2Flow(
		func() bool { return present },
		func() error {
			installCalls++
			if installCalls == 1 {
				return errors.New("网络超时")
			}
			present = true
			return nil
		},
		func(text string) bool { askTexts = append(askTexts, text); return true },
	)
	if !ok || installCalls != 2 || len(askTexts) != 2 || !strings.Contains(askTexts[1], "网络超时") {
		t.Fatalf("失败重试逻辑异常: ok=%v installCalls=%d texts=%v", ok, installCalls, askTexts)
	}

	// 第一次安装失败，用户在失败提示框点取消
	installCalls = 0
	askCalls := 0
	ok = ensureWebView2Flow(
		func() bool { return false },
		func() error { installCalls++; return errors.New("UAC 取消") },
		func(string) bool { askCalls++; return askCalls == 1 },
	)
	if ok || installCalls != 1 || askCalls != 2 {
		t.Fatalf("重试提示点取消应退出: ok=%v installCalls=%d askCalls=%d", ok, installCalls, askCalls)
	}
}
