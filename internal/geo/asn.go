package geo

// ASN 查询：走 Team Cymru 的 DNS 接口（纯 UDP 53，不发 HTTP，不加任何体积），
// 国内经阿里 DNS（223.5.5.5）解析，一个 IP 通常 70~400ms，和归属地查询并行。
//
//	<反转IP>.origin.asn.cymru.com  TXT → "45090 | 111.229.192.0/18 | CN | apnic | 2009-07-28"
//	AS<号>.asn.cymru.com           TXT → "45090 | CN | apnic | 2008-02-01 | TENCENT-NET-AP - Shenzhen ..., CN"

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ASNInfo 一个 IP 的自治域信息
type ASNInfo struct {
	ASN     int    `json:"asn"`
	Name    string `json:"name"`    // 短名（AS 名的第一段），如 CHINANET-BACKBONE
	Org     string `json:"org"`     // 完整注册名
	Prefix  string `json:"prefix"`  // 该 IP 所属 BGP 前缀
	Country string `json:"country"` // 注册国家
}

// String 拼成 "AS45090 TENCENT-NET-AP"，查不到返回空

var asnDNS = &net.Resolver{
	PreferGo: true,
	Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 1200 * time.Millisecond}
		conn, err := d.DialContext(ctx, "udp", "223.5.5.5:53")
		if err != nil {
			conn, err = d.DialContext(ctx, "udp", "119.29.29.29:53")
		}
		return conn, err
	},
}

var (
	asnMu    sync.Mutex
	asnByIP  = map[string]ASNInfo{}
	asnNames = map[int]string{} // ASN → 短名
	asnOrgs  = map[int]string{} // ASN → 完整名
)

// PrivateIP 是不是内网/保留地址（这类不查 ASN，直接当内网跳）
func PrivateIP(ip string) bool {
	p := net.ParseIP(ip)
	if p == nil {
		return true
	}
	if p.IsLoopback() || p.IsLinkLocalUnicast() || p.IsLinkLocalMulticast() || p.IsUnspecified() {
		return true
	}
	if p.To4() == nil {
		return true // 纯 IPv6 暂不查
	}
	return p.IsPrivate() || p.IsMulticast()
}

func txtLookup(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1600*time.Millisecond)
	defer cancel()
	list, err := asnDNS.LookupTXT(ctx, name)
	if err != nil || len(list) == 0 {
		return ""
	}
	return strings.Trim(list[0], "\" ")
}

// originASN 查 "ASN | 前缀 | 国家 | 注册局 | 分配日期"
func originASN(ip string) (ASNInfo, bool) {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return ASNInfo{}, false
	}
	rev := parts[3] + "." + parts[2] + "." + parts[1] + "." + parts[0]
	txt := txtLookup(rev + ".origin.asn.cymru.com")
	if txt == "" {
		return ASNInfo{}, false
	}
	f := strings.Split(txt, "|")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if len(f) < 3 || f[0] == "" || f[0] == "NA" {
		return ASNInfo{}, false
	}
	asn, err := strconv.Atoi(strings.Fields(f[0])[0])
	if err != nil || asn == 0 {
		return ASNInfo{}, false
	}
	info := ASNInfo{ASN: asn}
	if len(f) > 1 && f[1] != "NA" {
		info.Prefix = f[1]
	}
	if len(f) > 2 && f[2] != "NA" {
		info.Country = f[2]
	}
	info.Name, info.Org = asName(asn)
	return info, true
}

// asName 查 AS 的注册名，按 ASN 缓存（一次跟踪里通常只有几个不同的 AS）
func asName(asn int) (short, org string) {
	asnMu.Lock()
	if v, ok := asnNames[asn]; ok {
		s, o := v, asnOrgs[asn]
		asnMu.Unlock()
		return s, o
	}
	asnMu.Unlock()

	txt := txtLookup("AS" + strconv.Itoa(asn) + ".asn.cymru.com")
	if txt != "" {
		if i := strings.LastIndex(txt, "|"); i >= 0 {
			full := strings.TrimSpace(txt[i+1:])
			org = full
			short = full
			if j := strings.Index(full, " - "); j > 0 { // "CHINANET-BACKBONE - No.31,..."
				short = strings.TrimSpace(full[:j])
			}
			if k := strings.Index(short, ","); k > 0 { // 去掉尾部 ", CN"
				short = strings.TrimSpace(short[:k])
			}
			if len([]rune(short)) > 28 {
				short = string([]rune(short)[:28])
			}
		}
	}
	asnMu.Lock()
	asnNames[asn] = short
	asnOrgs[asn] = org
	if len(asnByIP) > 1024 {
		asnByIP = map[string]ASNInfo{}
	}
	asnMu.Unlock()
	return short, org
}

// ASNLookupBatch 并发查一批 IP 的 ASN，返回命中的那些（查不到的不出现在结果里）
func ASNLookupBatch(ips []string) map[string]ASNInfo {
	out := map[string]ASNInfo{}
	var todo []string

	asnMu.Lock()
	for _, ip := range ips {
		if PrivateIP(ip) {
			continue
		}
		if v, ok := asnByIP[ip]; ok {
			if v.ASN != 0 {
				out[ip] = v
			}
			continue
		}
		todo = append(todo, ip)
	}
	asnMu.Unlock()

	if len(todo) == 0 {
		return out
	}

	const workers = 8
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ip := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			info, ok := originASN(ip)
			mu.Lock()
			defer mu.Unlock()
			asnMu.Lock()
			asnByIP[ip] = info
			asnMu.Unlock()
			if ok {
				out[ip] = info
			}
		}(ip)
	}
	wg.Wait()
	return out
}
