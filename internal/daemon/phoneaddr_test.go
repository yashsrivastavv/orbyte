package daemon

import (
	"net"
	"strings"
	"testing"
)

func TestSuggestAddrsOnLinux(t *testing.T) {
	got := suggestAddrs([]ifaceAddr{
		{"docker0", net.ParseIP("172.17.0.1")},
		{"br-3f2a91", net.ParseIP("172.18.0.1")},
		{"virbr0", net.ParseIP("192.168.122.1")},
		{"veth12ab", net.ParseIP("10.0.0.5")},
		{"wlp0s20f3", net.ParseIP("192.168.29.40")},
		{"enp3s0", net.ParseIP("10.111.6.129")},
		{"tailscale0", net.ParseIP("100.101.45.12")},
		{"wlp0s20f3", net.ParseIP("fe80::1")},
		{"eth1", net.ParseIP("8.8.8.8")},
		{"en0", net.ParseIP("192.168.1.9")},
	})
	var lines []string
	for _, a := range got {
		lines = append(lines, a.Addr+" "+a.Label)
	}
	want := []string{
		"100.101.45.12:7734 Tailscale (tailscale0): works anywhere, encrypted",
		"192.168.29.40:7734 Wi-Fi (wlp0s20f3): same network only",
		"10.111.6.129:7734 Ethernet (enp3s0): same network only",
		"192.168.1.9:7734 Wi-Fi / Ethernet (en0): same network only",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(lines, "\n"))
	}
}
