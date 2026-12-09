package service

import (
	"os"
	"strconv"
	"strings"
)

// ConnFamilyStat 表示某个监听端口上已建立连接所使用的 IP 协议族数量。
//
// UdpV4/UdpV6 是另一个维度：QUIC 类协议（hysteria/tuic）走 UDP，没有
// 「已建立连接」这种内核状态，只能看出该协议族上有没有 UDP 套接字。
type ConnFamilyStat struct {
	V4 int `json:"v4"`
	V6 int `json:"v6"`
	// 该端口在对应协议族上存在 UDP 套接字（监听中或有 QUIC 会话）
	UdpV4 bool `json:"udpV4"`
	UdpV6 bool `json:"udpV6"`
}

const (
	procNetTCP  = "/proc/net/tcp"
	procNetTCP6 = "/proc/net/tcp6"
	procNetUDP  = "/proc/net/udp"
	procNetUDP6 = "/proc/net/udp6"

	// /proc/net/tcp{,6} 中 st 列的 01 表示 ESTABLISHED，0A 是 LISTEN。
	tcpStateEstablished = "01"

	// UDP 没有连接状态：07 是无对端的套接字（监听），01 是已 connect 的套接字。
	udpStateUnconnected = "07"
	udpStateConnected   = "01"

	// v4MappedPrefix 是 ::ffff:a.b.c.d 在 /proc/net/tcp6 里的前缀（前 10 字节为零 + 0xFFFF）。
	v4MappedPrefix = "0000000000000000FFFF"
)

// countEstablishedByPort 解析 /proc/net/tcp 与 /proc/net/tcp6 的内容，
// 按本地端口统计 ESTABLISHED 连接的协议族。
//
// 双栈监听（::）时 IPv4 客户端会以 ::ffff:a.b.c.d 的映射地址出现在 tcp6 里，
// 这类连接必须计入 IPv4，否则 IPv4 连接会被误判成 IPv6。
func countEstablishedByPort(tcp4, tcp6 []byte) map[int]*ConnFamilyStat {
	stats := make(map[int]*ConnFamilyStat)
	collect := func(data []byte, fromV6File bool) {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			// sl local_address rem_address st ...
			if len(fields) < 4 || fields[0] == "sl" {
				continue
			}
			if fields[3] != tcpStateEstablished {
				continue
			}
			port, v6, ok := parseProcLocalAddr(fields[1], fromV6File)
			if !ok {
				continue
			}
			st := stats[port]
			if st == nil {
				st = &ConnFamilyStat{}
				stats[port] = st
			}
			if v6 {
				st.V6++
			} else {
				st.V4++
			}
		}
	}
	collect(tcp4, false)
	collect(tcp6, true)
	return stats
}

// countUDPListenByPort 解析 /proc/net/udp 与 /proc/net/udp6 的内容，
// 按本地端口标记该端口的 UDP 套接字出现在哪些协议族上。
//
// 对 QUIC（hysteria2/tuic）来说内核里没有 ESTABLISHED 这类状态：服务端一个
// 无对端套接字收所有客户端，所以这里只能回答「v4/v6 上有没有在收包」，
// 不能回答「有几个客户端」。
//
// dualStack 为 true（net.ipv6.bindv6only=0，Linux 默认）时，绑定在 :: 上的
// UDP 套接字同样接收 v4-mapped 报文，这类套接字必须同时标记 v4 和 v6，
// 否则纯 v6 监听会被误报成「IPv4 不可用」。
func countUDPListenByPort(udp4, udp6 []byte, dualStack bool) map[int]*ConnFamilyStat {
	stats := make(map[int]*ConnFamilyStat)
	collect := func(data []byte, fromV6File bool) {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			// sl local_address rem_address st ...
			if len(fields) < 4 || fields[0] == "sl" {
				continue
			}
			if st := fields[3]; st != udpStateUnconnected && st != udpStateConnected {
				continue
			}
			port, v6, ok := parseProcLocalAddr(fields[1], fromV6File)
			if !ok {
				continue
			}
			s := stats[port]
			if s == nil {
				s = &ConnFamilyStat{}
				stats[port] = s
			}
			if !v6 {
				s.UdpV4 = true
				continue
			}
			s.UdpV6 = true
			if dualStack && isUnspecifiedProcAddr(fields[1]) {
				s.UdpV4 = true
			}
		}
	}
	collect(udp4, false)
	collect(udp6, true)
	return stats
}

// isUnspecifiedProcAddr 判断 /proc 地址字段是否为不指定地址（全零，即 0.0.0.0 或 ::）。
func isUnspecifiedProcAddr(field string) bool {
	idx := strings.LastIndex(field, ":")
	if idx <= 0 {
		return false
	}
	return strings.Trim(field[:idx], "0") == ""
}

// parseProcLocalAddr 解析 "0100007F:1F90" 形式的本地地址，返回端口与是否为真实 IPv6。
func parseProcLocalAddr(field string, fromV6File bool) (int, bool, bool) {
	idx := strings.LastIndex(field, ":")
	if idx <= 0 || idx == len(field)-1 {
		return 0, false, false
	}
	port64, err := strconv.ParseInt(field[idx+1:], 16, 32)
	if err != nil || port64 <= 0 {
		return 0, false, false
	}
	addr := field[:idx]
	if !fromV6File {
		return int(port64), false, true
	}
	// tcp6 里出现的 v4-mapped 地址按 IPv4 计
	if strings.HasPrefix(strings.ToUpper(addr), v4MappedPrefix) {
		return int(port64), false, true
	}
	return int(port64), true, true
}

// establishedConnFamilies 读取当前内核的连接表，按本地端口统计协议族。
// TCP 侧统计 ESTABLISHED 连接数；UDP 侧只标记该协议族有没有套接字
// （QUIC 无连接状态，hysteria 这类入站只能靠这个维度）。
// 读取失败（非 Linux 或权限不足）时对应维度留空，调用方按“没有连接”处理。
func (s *InboundService) establishedConnFamilies() map[int]*ConnFamilyStat {
	stats := make(map[int]*ConnFamilyStat)
	tcp4 := readProcOrNil(procNetTCP)
	tcp6 := readProcOrNil(procNetTCP6)
	if tcp4 != nil || tcp6 != nil {
		for port, st := range countEstablishedByPort(tcp4, tcp6) {
			stats[port] = st
		}
	}
	for port, st := range countUDPListenByPort(readProcOrNil(procNetUDP), readProcOrNil(procNetUDP6), !ipv6BindOnly()) {
		cur := stats[port]
		if cur == nil {
			cur = &ConnFamilyStat{}
			stats[port] = cur
		}
		cur.UdpV4 = st.UdpV4
		cur.UdpV6 = st.UdpV6
	}
	return stats
}

// readProcOrNil 读 /proc 下的表文件，读不到就返回 nil（调用方按空表处理）。
func readProcOrNil(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

// ipv6BindOnly 读 net.ipv6.bindv6only：为 1 时绑定 :: 的套接字只收 IPv6。
// 读不到按 Linux 默认值 0（双栈）处理。
func ipv6BindOnly() bool {
	data, err := os.ReadFile("/proc/sys/net/ipv6/bindv6only")
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(data)) == "1"
}
