// Package geo 查 IP 归属地。
//
// 为了不给 exe 增加 crypto/tls + net/http 那 2MB 体积，这里直接手写一个
// 极简 HTTP/1.1 GET（只走明文 80 端口）。
// 数据源优先用百度 opendata（国内机房、RTT 十几毫秒、中文地名），
// 查不到再退回 ip-api.com 兜底。
// 结果带内存缓存，避免重复请求和被限流。
package geo

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const httpTimeout = 5 * time.Second

var (
	mu    sync.Mutex
	cache = map[string]string{}
)

// LookupBatch 一次性查一批 IP，返回 ip → 归属地文本（内网直接给「内网」）。
//
// ip-api 的免费批量接口一次能塞 100 个 IP，而且只要一次往返：从国内访问它的
// RTT 本来就有 2~3 秒，逐跳串行查会把一次 30 跳的跟踪拖到一分钟以上，
// 批量查则无论几跳都只等这一轮。批量失败时退回逐条并发（4 路）。
func LookupBatch(ips []string) map[string]string {
	out := make(map[string]string, len(ips))
	var pending []string
	seen := make(map[string]bool, len(ips))

	for _, raw := range ips {
		ip := strings.Trim(strings.TrimSpace(raw), "[]")
		if ip == "" || seen[ip] {
			continue
		}
		seen[ip] = true
		parsed := net.ParseIP(ip)
		if parsed == nil {
			continue
		}
		if isLAN(parsed) {
			out[ip] = "内网"
			continue
		}
		mu.Lock()
		v, ok := cache[ip]
		mu.Unlock()
		if ok {
			out[ip] = v
			continue
		}
		pending = append(pending, ip)
	}
	if len(pending) == 0 {
		return out
	}

	// 1) 先全部走百度（国内接口，一条十几毫秒，5 路并发足够 30 跳一轮出完）
	found, left := queryAll(pending, fromBaidu, 5)
	for ip, text := range found {
		out[ip] = text
		putCache(ip, text)
	}
	if len(left) == 0 {
		return out
	}

	// 2) 百度没查到的，退回 ip-api 批量（一次往返最多 100 个 IP）
	if got, ok := batchQuery(left); ok {
		for ip, text := range got {
			if text != "" {
				out[ip] = text
				putCache(ip, text)
			}
		}
		return out
	}

	// 3) 批量接口也挂了：逐条并发兜底，四条一路足够快也不会被限流
	got, _ := queryAll(left, fromIPAPI, 4)
	for ip, text := range got {
		out[ip] = text
		putCache(ip, text)
	}
	return out
}

// queryAll 并发跑 fn，返回查到的（ip→文本）与没查到的 IP 列表。
// fn 必须是线程安全的纯查询函数。
func queryAll(ips []string, fn func(string) string, workers int) (map[string]string, []string) {
	if workers < 1 {
		workers = 1
	}
	found := make(map[string]string, len(ips))
	failed := make([]string, 0, len(ips))
	var mu sync.Mutex
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, ip := range ips {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			sem <- struct{}{}
			text := fn(ip)
			<-sem
			mu.Lock()
			if text != "" {
				found[ip] = text
			} else {
				failed = append(failed, ip)
			}
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	return found, failed
}

func isLAN(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsUnspecified() || ip.IsMulticast()
}

func putCache(ip, text string) {
	mu.Lock()
	if len(cache) > 512 {
		cache = map[string]string{}
	}
	cache[ip] = text
	mu.Unlock()
}

const batchURL = "http://ip-api.com/batch?lang=zh-CN&fields=query,status,country,regionName,city,isp"

// batchQuery 走 ip-api 的批量接口；返回的 map 里查不到的 IP 不在其中
func batchQuery(ips []string) (map[string]string, bool) {
	req := make([]map[string]string, 0, len(ips))
	for _, ip := range ips {
		req = append(req, map[string]string{"query": ip})
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, false
	}
	body, err := httpDo("POST", batchURL, payload)
	if err != nil {
		return nil, false
	}
	return parseBatch(body)
}

// parseBatch 解析 ip-api /batch 的返回数组；返回的 map 里查不到的 IP 不在其中
func parseBatch(body []byte) (map[string]string, bool) {
	var arr []struct {
		Query      string `json:"query"`
		Status     string `json:"status"`
		Country    string `json:"country"`
		RegionName string `json:"regionName"`
		City       string `json:"city"`
		ISP        string `json:"isp"`
	}
	if json.Unmarshal(body, &arr) != nil || len(arr) == 0 {
		return nil, false
	}
	out := make(map[string]string, len(arr))
	for _, r := range arr {
		if r.Status != "success" {
			continue
		}
		if text := join(r.Country, r.RegionName, r.City, r.ISP); text != "" {
			out[r.Query] = text
		}
	}
	return out, true
}

// 百度 opendata 的 IP 归属地接口：国内直连、明文 80 端口、返回 UTF-8 中文
const baiduURL = "http://opendata.baidu.com/api.php?resource_id=6006&oe=utf8&query="

// fromBaidu 走百度接口查一条；返回“省 市 · 运营商”这样的文本，查不到返回空
func fromBaidu(ip string) string {
	body, err := httpGet(baiduURL + ip)
	if err != nil {
		return ""
	}
	var r struct {
		Status string `json:"status"`
		Data   []struct {
			Location string `json:"location"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &r) != nil || r.Status != "0" || len(r.Data) == 0 {
		return ""
	}
	loc := strings.TrimSpace(r.Data[0].Location)
	if loc == "" {
		return ""
	}
	// 内网/保留地址不入库
	for _, bad := range []string{"内网", "局域网", "保留", "未知", "本机"} {
		if strings.Contains(loc, bad) {
			return ""
		}
	}

	// 百度返回形如「上海市上海市 电信」，省市名会重复，需要拆词去重
	seen := make(map[string]bool, 4)
	var names, isps []string
	for _, tok := range strings.Fields(loc) {
		tok = dedupeDoubled(strings.TrimSpace(tok))
		if tok == "" || seen[tok] {
			continue
		}
		seen[tok] = true
		if looksISP(tok) {
			isps = append(isps, tok)
		} else {
			names = append(names, tok)
		}
	}
	out := strings.Join(names, " ")
	if len(isps) > 0 {
		if out != "" {
			out += " · "
		}
		out += strings.Join(isps, " ")
	}
	return out
}

// dedupeDoubled 把「上海市上海市」这种前后半段完全相同的词压成「上海市」
func dedupeDoubled(s string) string {
	r := []rune(s)
	n := len(r)
	if n >= 4 && n%2 == 0 && string(r[:n/2]) == string(r[n/2:]) {
		return string(r[:n/2])
	}
	return s
}

// looksISP 判断一个词是不是运营商名（百度把省市和运营商用空格混在一起返回）
func looksISP(s string) bool {
	for _, k := range []string{
		"电信", "联通", "移动", "铁通", "广电", "有线", "宽带", "教育网", "科技网",
		"通信", "云计算", "数据中心", "机房", "阿里云", "腾讯云", "华为云", "金山云",
		"百度", "世纪互联", "鹏博士", "歌华", "方正", "长城", "联通", "中信", "网宿",
	} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func fromIPAPI(ip string) string {
	var r struct {
		Status     string `json:"status"`
		Country    string `json:"country"`
		RegionName string `json:"regionName"`
		City       string `json:"city"`
		ISP        string `json:"isp"`
		Org        string `json:"org"`
	}
	body, err := httpGet("http://ip-api.com/json/" + ip + "?lang=zh-CN&fields=status,country,regionName,city,isp,org")
	if err != nil {
		return ""
	}
	if json.Unmarshal(body, &r) != nil || r.Status != "success" {
		return ""
	}
	isp := r.ISP
	if isp == "" {
		isp = r.Org
	}
	return join(r.Country, r.RegionName, r.City, isp)
}

// join 拼「国家 省 市 · 运营商」，去掉重复的省市名
func join(parts ...string) string {
	if len(parts) == 0 {
		return ""
	}
	isp := strings.TrimSpace(parts[len(parts)-1])
	parts = parts[:len(parts)-1]
	loc := make([]string, 0, 3)
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		dup := false
		for _, q := range loc {
			if q == p {
				dup = true
				break
			}
		}
		if !dup {
			loc = append(loc, p)
		}
	}
	out := strings.Join(loc, " ")
	if isp == "" {
		return out
	}
	if out == "" {
		return isp
	}
	return out + " · " + isp
}

/* ---------------------------- 极简 HTTP 客户端 ---------------------------- */

func httpGet(rawURL string) ([]byte, error) {
	return httpDo("GET", rawURL, nil)
}

func httpDo(method, rawURL string, payload []byte) ([]byte, error) {
	const maxBody = 1 << 20 // 所有响应分支共用的上限
	host, port, path, err := splitURL(rawURL)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), httpTimeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(httpTimeout))

	req := method + " " + path + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"User-Agent: sshconsole/1.0\r\n" +
		"Accept: application/json\r\n" +
		"Connection: close\r\n"
	if payload != nil {
		req += "Content-Type: application/json\r\n" +
			"Content-Length: " + strconv.Itoa(len(payload)) + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return nil, err
	}
	if len(payload) > 0 {
		if _, err := conn.Write(payload); err != nil {
			return nil, err
		}
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.Contains(statusLine, " 200") {
		return nil, fmt.Errorf("HTTP %s", strings.TrimSpace(statusLine))
	}

	chunked := false
	length := int64(-1)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:i]))
		val := strings.TrimSpace(line[i+1:])
		switch key {
		case "transfer-encoding":
			chunked = strings.Contains(strings.ToLower(val), "chunked")
		case "content-length":
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				length = n
			}
		}
	}

	if chunked {
		var out []byte
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return nil, err
			}
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			n, err := strconv.ParseInt(strings.TrimSpace(strings.SplitN(line, ";", 2)[0]), 16, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("无效的 HTTP 分块长度")
			}
			if n == 0 {
				return out, nil
			}
			if n > int64(maxBody-len(out)) {
				return nil, fmt.Errorf("HTTP 响应超过 1MiB 上限")
			}
			buf := make([]byte, int(n))
			if _, err := io.ReadFull(br, buf); err != nil {
				return nil, err
			}
			out = append(out, buf...)
			var crlf [2]byte
			if _, err := io.ReadFull(br, crlf[:]); err != nil || string(crlf[:]) != "\r\n" {
				return nil, fmt.Errorf("无效的 HTTP 分块结尾")
			}
		}
	}
	if length >= 0 {
		if length > maxBody {
			return nil, fmt.Errorf("HTTP 响应超过 1MiB 上限")
		}
		buf := make([]byte, int(length))
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}
	return io.ReadAll(io.LimitReader(br, maxBody))
}

func splitURL(raw string) (host, port, path string, err error) {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	hostport := s
	path = "/"
	if i := strings.IndexByte(s, '/'); i >= 0 {
		hostport = s[:i]
		path = s[i:]
	}
	host, port = hostport, "80"
	if i := strings.LastIndex(hostport, ":"); i >= 0 {
		host = hostport[:i]
		port = hostport[i+1:]
	}
	if host == "" {
		return "", "", "", fmt.Errorf("地址无效：%s", raw)
	}
	return host, port, path, nil
}
