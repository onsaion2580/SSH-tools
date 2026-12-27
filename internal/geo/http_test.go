package geo

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

func serveRawHTTP(t *testing.T, response string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" || line == "\n" {
				break
			}
		}
		_, _ = conn.Write([]byte(response))
	}()
	return "http://" + ln.Addr().String() + "/"
}

func TestHTTPDoRejectsOversizedChunk(t *testing.T) {
	url := serveRawHTTP(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n7fffffff\r\n")
	body, err := httpDo("GET", url, nil)
	if err == nil || !strings.Contains(err.Error(), "1MiB") {
		t.Fatalf("超大分块应被上限拦截，body=%d err=%v", len(body), err)
	}
}

func TestHTTPDoReadsChunkedResponse(t *testing.T) {
	url := serveRawHTTP(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\ntest\r\n0\r\n\r\n")
	body, err := httpDo("GET", url, nil)
	if err != nil || string(body) != "test" {
		t.Fatalf("正常分块响应读取失败：body=%q err=%v", body, err)
	}
}
