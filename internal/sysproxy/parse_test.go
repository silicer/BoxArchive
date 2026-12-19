package sysproxy

import "testing"

func TestParseInboundProxy(t *testing.T) {
	t.Run("prefers mixed over http and socks and normalizes wildcard", func(t *testing.T) {
		raw := []byte(`{
			"inbounds": [
				{"type": "socks", "listen": "127.0.0.1", "listen_port": 1080},
				{"type": "http", "listen": "127.0.0.1", "listen_port": 8080},
				{"type": "mixed", "listen": "0.0.0.0", "listen_port": 7890}
			]
		}`)
		ep, err := ParseInboundProxy(raw)
		if err != nil {
			t.Fatal(err)
		}
		if ep.Type != "mixed" || ep.Host != "127.0.0.1" || ep.Port != 7890 {
			t.Fatalf("unexpected endpoint: %+v", ep)
		}
	})

	t.Run("prefers http over socks and normalizes ipv6 wildcard", func(t *testing.T) {
		raw := []byte(`{
			"inbounds": [
				{"type": "socks", "listen": "::", "listen_port": 1080},
				{"type": "http", "listen": "::", "listen_port": 8118}
			]
		}`)
		ep, err := ParseInboundProxy(raw)
		if err != nil {
			t.Fatal(err)
		}
		if ep.Type != "http" || ep.Host != "127.0.0.1" || ep.Port != 8118 {
			t.Fatalf("unexpected endpoint: %+v", ep)
		}
	})

	t.Run("skips tun and missing port", func(t *testing.T) {
		raw := []byte(`{
			"inbounds": [
				{"type": "tun"},
				{"type": "mixed", "listen": "127.0.0.1"}
			]
		}`)
		if _, err := ParseInboundProxy(raw); err == nil {
			t.Fatal("expected error when no usable inbound port exists")
		}
	})
}
