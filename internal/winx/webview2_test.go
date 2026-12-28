//go:build windows

package winx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasWebView2AndProxyOnHost(t *testing.T) {
	if !HasWebView2() {
		t.Fatal("开发机应已安装 WebView2 运行时，HasWebView2 应返回 true")
	}
	p := systemProxyURL()
	t.Logf("HasWebView2=true, systemProxy=%v", p)
}

func TestDownloadAndSignatureVerify(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "setup.exe")
	if err := downloadWebView2Setup(dst); err != nil {
		t.Fatalf("官方引导安装器下载或验签失败: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || len(data) < 500000 || data[0] != 'M' || data[1] != 'Z' {
		t.Fatalf("下载产物不是有效 PE: len=%d err=%v", len(data), err)
	}
	if err := verifyMicrosoftSignature(dst); err != nil {
		t.Fatalf("微软数字签名校验失败: %v", err)
	}

	// 篡改一个字节后 Authenticode 哈希校验必须失败
	tampered := filepath.Join(t.TempDir(), "tampered.exe")
	bad := append([]byte(nil), data...)
	bad[len(bad)/2] ^= 0xFF
	if err := os.WriteFile(tampered, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyMicrosoftSignature(tampered); err == nil {
		t.Fatal("篡改后的安装器不应通过签名校验")
	}
}

func TestVersionCompareAndLocalFind(t *testing.T) {
	if compareVersion("159.0.4402.78", "159.0.4402.72") <= 0 {
		t.Fatal("版本比较错误")
	}
	if parseVersion("SetupMetrics") != nil {
		t.Fatal("SetupMetrics 不应被识别为版本目录")
	}
	d, v, _ := findLocalWebView2Runtime()
	if d == "" || v == "" {
		t.Fatal("开发机上应找到本地运行时目录")
	}
	t.Logf("local runtime dir=%s ver=%s", d, v)
}
