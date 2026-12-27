// Package latency 每秒探测一次到服务器的网络延迟。
// 优先用 Windows 原生 ICMP（IcmpSendEcho，不需要管理员），
// 目标不可解析或不支持 IPv4 时退化为 TCP 连接耗时。
package latency

import (
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Event 一次探测结果
type Event struct {
	Type string   `json:"type"`
	OK   bool     `json:"ok"`
	Ms   *float64 `json:"ms"`
	Host string   `json:"host"`
	TS   int64    `json:"ts"`
}

var (
	iphlpapi        = syscall.NewLazyDLL("iphlpapi.dll")
	procIcmpCreate  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmpSend    = iphlpapi.NewProc("IcmpSendEcho")
	procIcmpCloseFn = iphlpapi.NewProc("IcmpCloseHandle")
)

// icmpEchoReply 与 Windows ICMP_ECHO_REPLY 前 24 字节对齐
type icmpEchoReply struct {
	Address       uint32
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uint64
}

// Pinger 持续探测
type Pinger struct {
	host string
	port int
	emit func(Event)
	stop chan struct{}
	once sync.Once
}

// Start 启动探测循环，每秒一发
func Start(host string, port int, emit func(Event)) *Pinger {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	p := &Pinger{host: host, port: port, emit: emit, stop: make(chan struct{})}
	go p.loop()
	return p
}

// Stop 结束探测
func (p *Pinger) Stop() {
	p.once.Do(func() { close(p.stop) })
}

func (p *Pinger) loop() {
	var ip4 uint32
	if ips, err := net.LookupIP(p.host); err == nil {
		for _, ip := range ips {
			if v4 := ip.To4(); v4 != nil {
				ip4 = binary.LittleEndian.Uint32(v4)
				break
			}
		}
	}
	var handle uintptr
	if ip4 != 0 {
		if h, _, _ := procIcmpCreate.Call(); h != 0 && h != uintptr(^uintptr(0)) {
			handle = h
			defer procIcmpCloseFn.Call(handle)
		}
	}

	t := time.NewTicker(time.Second)
	defer t.Stop()
	// 立刻先来一发，用户连上就能看到数字
	p.probe(handle, ip4)
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.probe(handle, ip4)
		}
	}
}

func (p *Pinger) probe(handle uintptr, ip4 uint32) {
	ms, ok := p.icmp(handle, ip4)
	if !ok {
		ms, ok = p.tcp()
	}
	ev := Event{Type: "ping", OK: ok, Host: p.host, TS: time.Now().UnixMilli()}
	if ok {
		v := ms
		ev.Ms = &v
	}
	p.emit(ev)
}

func (p *Pinger) icmp(handle uintptr, ip4 uint32) (float64, bool) {
	if handle == 0 || ip4 == 0 {
		return 0, false
	}
	req := []byte{'s', 's', 'h', 'c', 'o', 'n', 's', 'o', 'l', 'e', 0, 0, 0, 0, 0, 0}
	reply := make([]byte, 1024)
	r1, _, _ := procIcmpSend.Call(
		handle,
		uintptr(ip4),
		uintptr(unsafe.Pointer(&req[0])),
		uintptr(len(req)),
		0,
		uintptr(unsafe.Pointer(&reply[0])),
		uintptr(len(reply)),
		1000,
	)
	if r1 == 0 {
		return 0, false
	}
	rep := (*icmpEchoReply)(unsafe.Pointer(&reply[0]))
	if rep.Status != 0 {
		return 0, false
	}
	return float64(rep.RoundTripTime), true
}

func (p *Pinger) tcp() (float64, bool) {
	port := p.port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(p.host, itoa(port))
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 1200*time.Millisecond)
	if err != nil {
		return 0, false
	}
	_ = conn.Close()
	return float64(time.Since(start).Microseconds()) / 1000, true
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}
