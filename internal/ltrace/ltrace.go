// Package ltrace 在本机（Windows）用 ICMP 逐跳探测到目标的路由。
//
// 为什么不用远端的 traceroute/mtr：那些工具是从服务器往外发，
// 目标是服务器自己的公网 IP 时永远只有 1~2 跳。用户要看的是
// 「本机 → 家里的路由器 → 运营商 → 骨干 → 目标服务器」这一整条路，
// 只能从本机发。
//
// 用 iphlpapi 的 IcmpSendEcho（不需要管理员权限，也不用 raw socket），
// 每跳发 3 个包，靠不断递增 TTL 收集途经路由器。
package ltrace

import (
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	iphlpapi            = syscall.NewLazyDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = iphlpapi.NewProc("IcmpSendEcho")
	ws2_32              = syscall.NewLazyDLL("ws2_32.dll")
	procInetAddr        = ws2_32.NewProc("inet_addr")
)

// IP_OPTION_INFORMATION（x64 下 16 字节）
type ipOptionInformation struct {
	Ttl         uint8
	Tos         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// ICMP_ECHO_REPLY（x64 下 40 字节）
type icmpEchoReply struct {
	Address       uint32
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uintptr
	Options       ipOptionInformation
}

const (
	statusSuccess          = 0
	statusTTLExpired       = 11013 // IP_TTL_EXPIRED_TRANSIT
	statusTTLExpiredReasm  = 11012
	statusNetUnreachable   = 11002
	statusHostUnreachable  = 11003
	statusProtoUnreachable = 11004
	statusPortUnreachable  = 11005
	statusTimeout          = 11010
	statusGeneralFailure   = 11050

	replyBufSize = 4096
	probeData    = "sshconsole-trace"
)

// Hop 是一跳的探测结果
type Hop struct {
	N    int       `json:"n"`
	IP   string    `json:"ip"`
	RTT  []float64 `json:"rtt"`  // 每次探测的往返毫秒（超时不入列）
	Loss float64   `json:"loss"` // 丢包率 0~100
	Avg  float64   `json:"avg"`  // 成功探测的平均毫秒
	Note string    `json:"note,omitempty"`
}

// Result 是整次跟踪的结果
type Result struct {
	Target  string
	LocalIP string
	Hops    []Hop
	Reached bool
}

// LocalIP 取本机到目标会用的那张网卡的地址（UDP connect 不发包，只选路）
func LocalIP(target string) string {
	target = strings.Trim(strings.TrimSpace(target), "[]")
	addr := target
	if _, _, err := net.SplitHostPort(target); err != nil {
		addr = net.JoinHostPort(target, "9")
	}
	c, err := net.Dial("udp", addr)
	if err != nil {
		return ""
	}
	defer c.Close()
	if u, ok := c.LocalAddr().(*net.UDPAddr); ok {
		return u.IP.String()
	}
	return ""
}

func resolve(target string) (net.IP, error) {
	target = strings.Trim(strings.TrimSpace(target), "[]")
	if ip := net.ParseIP(target); ip != nil {
		if ip.To4() == nil {
			return nil, fmt.Errorf("本机 ICMP 路由跟踪暂只支持 IPv4：%s", target)
		}
		return ip, nil
	}
	addrs, err := net.LookupHost(target)
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			return ip, nil
		}
	}
	return nil, fmt.Errorf("无法解析 %s 的 IPv4 地址", target)
}

func ipToUint32(ip net.IP) uint32 {
	v4 := ip.To4()
	if v4 == nil {
		return 0
	}
	return uint32(v4[0]) | uint32(v4[1])<<8 | uint32(v4[2])<<16 | uint32(v4[3])<<24
}

func uint32ToIP(v uint32) string {
	if v == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

// Trace 逐跳探测。onHop 每完成一跳回调一次；maxHops 上限 30；
// 每跳 probes 次探测，单次超时约 1 秒。
func Trace(target string, maxHops, probes int, onHop func(Hop)) (*Result, error) {
	ip, err := resolve(target)
	if err != nil {
		return nil, err
	}
	if maxHops <= 0 {
		maxHops = 30
	}
	if probes <= 0 {
		probes = 3
	}

	h, _, e := procIcmpCreateFile.Call()
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return nil, fmt.Errorf("IcmpCreateFile 失败：%v", e)
	}
	defer procIcmpCloseHandle.Call(h)

	dest := ipToUint32(ip)
	res := &Result{Target: ip.String(), LocalIP: LocalIP(target)}
	payload := []byte(probeData)
	timeoutMs := uint32(1000)

	for ttl := 1; ttl <= maxHops; ttl++ {
		opts := ipOptionInformation{Ttl: uint8(ttl)}
		hop := Hop{N: ttl}
		var addr uint32
		var note string
		reached := false

		for i := 0; i < probes; i++ {
			buf := make([]byte, replyBufSize)
			r, _, _ := procIcmpSendEcho.Call(
				h,
				uintptr(dest),
				uintptr(unsafe.Pointer(&payload[0])),
				uintptr(len(payload)),
				uintptr(unsafe.Pointer(&opts)),
				uintptr(unsafe.Pointer(&buf[0])),
				uintptr(len(buf)),
				uintptr(timeoutMs),
			)
			if r == 0 {
				continue // 这一发完全没回音，按超时算
			}
			rep := (*icmpEchoReply)(unsafe.Pointer(&buf[0]))
			switch rep.Status {
			case statusSuccess:
				hop.RTT = append(hop.RTT, float64(rep.RoundTripTime))
				if rep.Address == dest {
					reached = true
				}
				if addr == 0 {
					addr = rep.Address
				}
			case statusTTLExpired, statusTTLExpiredReasm:
				hop.RTT = append(hop.RTT, float64(rep.RoundTripTime))
				if addr == 0 {
					addr = rep.Address
				}
			case statusTimeout:
				// 超时，不计入 RTT
			case statusNetUnreachable:
				note = "网络不可达"
				if addr == 0 {
					addr = rep.Address
				}
			case statusHostUnreachable:
				note = "主机不可达"
				if addr == 0 {
					addr = rep.Address
				}
			case statusProtoUnreachable:
				note = "协议不可达"
			case statusPortUnreachable:
				note = "端口不可达"
			case statusGeneralFailure:
				if addr == 0 {
					addr = rep.Address
				}
			default:
				if addr == 0 {
					addr = rep.Address
				}
			}
			time.Sleep(30 * time.Millisecond)
		}

		hop.IP = uint32ToIP(addr)
		hop.Loss = float64(probes-len(hop.RTT)) / float64(probes) * 100
		if len(hop.RTT) > 0 {
			sum := 0.0
			for _, v := range hop.RTT {
				sum += v
			}
			hop.Avg = sum / float64(len(hop.RTT))
		}
		hop.Note = note
		res.Hops = append(res.Hops, hop)
		if onHop != nil {
			onHop(hop)
		}
		if reached {
			res.Reached = true
			break
		}
	}
	return res, nil
}
