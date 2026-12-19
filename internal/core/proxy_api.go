package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxGRPCWebFrameBytes = 16 << 20
	clashDelayWorkers    = 8
)

// ProxyItem represents a single member node or nested outbound inside a group.
type ProxyItem struct {
	Tag       string
	Type      string
	DelayMs   int       // 0 means untested, <0 means timeout/error
	DelayTime time.Time // last urltest timestamp if known
}

// ProxyGroup represents a selector or urltest outbound group.
type ProxyGroup struct {
	Tag        string
	Type       string // "selector" | "urltest"
	Selectable bool
	Selected   string
	Items      []ProxyItem
}

// ProxyClient talks to a local sing-box control API over loopback without
// routing through the OS system proxy.
type ProxyClient struct {
	ep           ControlEndpoint
	httpClient   *http.Client
	streamClient *http.Client
}

// NewProxyClient constructs a ProxyClient for ep.
func NewProxyClient(ep ControlEndpoint) *ProxyClient {
	transport := &http.Transport{
		Proxy:               nil, // Never loop loopback API traffic through OS system proxy.
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}
	return &ProxyClient{
		ep: ep,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   15 * time.Second,
		},
		streamClient: &http.Client{
			Transport: transport,
			Timeout:   0, // Stream lifetime controlled by ctx.
		},
	}
}

// Endpoint returns the control endpoint used by this client.
func (c *ProxyClient) Endpoint() ControlEndpoint {
	if c == nil {
		return ControlEndpoint{}
	}
	return c.ep
}

// Close closes idle transport connections.
func (c *ProxyClient) Close() {
	if c == nil {
		return
	}
	if tr, ok := c.httpClient.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func (c *ProxyClient) baseURL() string {
	return "http://" + c.ep.Addr
}

func (c *ProxyClient) applyAuth(req *http.Request) {
	if c.ep.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.ep.Secret)
	}
}

// SubscribeGroups streams group snapshots from sing-box >= 1.14 native gRPC-Web API.
func (c *ProxyClient) SubscribeGroups(ctx context.Context, onGroups func([]ProxyGroup)) error {
	if c.ep.Mode != ControlModeSingBoxAPI {
		return errors.New("当前控制后端不支持 SubscribeGroups")
	}
	body := encodeGRPCWebFrame(0x00, nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL()+"/daemon.StartedService/SubscribeGroups", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc-web+proto")
	req.Header.Set("Accept", "application/grpc-web+proto")
	req.Header.Set("X-Grpc-Web", "1")
	c.applyAuth(req)

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("SubscribeGroups HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	br := bufio.NewReader(resp.Body)
	for {
		flags, payload, err := readGRPCWebFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if err := checkGRPCHeaders(resp.Header); err != nil {
					return err
				}
				return nil
			}
			return err
		}
		if flags&0x80 != 0 {
			return parseGRPCWebTrailers(payload)
		}
		if flags&0x01 != 0 {
			return errors.New("不支持压缩的 gRPC-Web 响应帧")
		}
		groups, err := decodeGroupsMessage(payload)
		if err != nil {
			return fmt.Errorf("解析 Groups protobuf 失败: %w", err)
		}
		if onGroups != nil {
			onGroups(groups)
		}
	}
}

// SelectOutbound switches the active member of a selector group.
func (c *ProxyClient) SelectOutbound(ctx context.Context, groupTag, outboundTag string) error {
	switch c.ep.Mode {
	case ControlModeSingBoxAPI:
		var msg []byte
		msg = appendProtoString(msg, 1, groupTag)
		msg = appendProtoString(msg, 2, outboundTag)
		return c.unaryGRPCWeb(ctx, "/daemon.StartedService/SelectOutbound", msg)
	case ControlModeClashAPI:
		payload, err := json.Marshal(map[string]string{"name": outboundTag})
		if err != nil {
			return err
		}
		target := c.baseURL() + "/proxies/" + url.PathEscape(groupTag)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		c.applyAuth(req)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
			return fmt.Errorf("切换节点失败 (HTTP %d): %s", resp.StatusCode, readErrorSnippet(resp.Body))
		}
		return nil
	default:
		return errors.New("控制 API 未就绪")
	}
}

// TriggerNativeURLTest asks sing-box >= 1.14 to run a URLTest for a group or single outbound.
func (c *ProxyClient) TriggerNativeURLTest(ctx context.Context, outboundTag string) error {
	if c.ep.Mode != ControlModeSingBoxAPI {
		return errors.New("当前控制后端不支持原生 URLTest")
	}
	var msg []byte
	msg = appendProtoString(msg, 1, outboundTag)
	return c.unaryGRPCWeb(ctx, "/daemon.StartedService/URLTest", msg)
}

func (c *ProxyClient) unaryGRPCWeb(ctx context.Context, path string, protoPayload []byte) error {
	frame := encodeGRPCWebFrame(0x00, protoPayload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL()+path, bytes.NewReader(frame))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc-web+proto")
	req.Header.Set("Accept", "application/grpc-web+proto")
	req.Header.Set("X-Grpc-Web", "1")
	c.applyAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s HTTP %d: %s", path, resp.StatusCode, readErrorSnippet(resp.Body))
	}

	br := bufio.NewReader(resp.Body)
	sawTrailer := false
	for {
		flags, payload, err := readGRPCWebFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if !sawTrailer {
					return checkGRPCHeaders(resp.Header)
				}
				return nil
			}
			return err
		}
		if flags&0x80 != 0 {
			sawTrailer = true
			if err := parseGRPCWebTrailers(payload); err != nil {
				return err
			}
		} else if flags&0x01 != 0 {
			return errors.New("不支持压缩的 gRPC-Web 响应帧")
		}
	}
}

// FetchClashGroups loads selector/urltest groups from Clash API GET /proxies.
func (c *ProxyClient) FetchClashGroups(ctx context.Context) ([]ProxyGroup, error) {
	if c.ep.Mode != ControlModeClashAPI {
		return nil, errors.New("当前控制后端不是 Clash API")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL()+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	c.applyAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取代理组失败 (HTTP %d): %s", resp.StatusCode, readErrorSnippet(resp.Body))
	}

	var raw struct {
		Proxies map[string]struct {
			Name    string   `json:"name"`
			Type    string   `json:"type"`
			Now     string   `json:"now"`
			All     []string `json:"all"`
			History []struct {
				Time  string `json:"time"`
				Delay int    `json:"delay"`
			} `json:"history"`
		} `json:"proxies"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("解析 Clash API 代理列表失败: %w", err)
	}

	groups := make([]ProxyGroup, 0)
	for key, entry := range raw.Proxies {
		if len(entry.All) == 0 {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(entry.Type))
		var normType string
		switch typ {
		case "selector":
			normType = "selector"
		case "urltest", "url-test":
			normType = "urltest"
		default:
			continue
		}
		tag := strings.TrimSpace(entry.Name)
		if tag == "" {
			tag = key
		}
		items := make([]ProxyItem, 0, len(entry.All))
		for _, member := range entry.All {
			item := ProxyItem{Tag: member}
			if mInfo, ok := raw.Proxies[member]; ok {
				item.Type = strings.ToLower(strings.TrimSpace(mInfo.Type))
				if len(mInfo.History) > 0 {
					last := mInfo.History[len(mInfo.History)-1]
					item.DelayMs = last.Delay
					if ts, err := time.Parse(time.RFC3339Nano, last.Time); err == nil {
						item.DelayTime = ts
					}
				}
			}
			items = append(items, item)
		}
		groups = append(groups, ProxyGroup{
			Tag:        tag,
			Type:       normType,
			Selectable: normType == "selector",
			Selected:   entry.Now,
			Items:      items,
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		gi := strings.EqualFold(groups[i].Tag, "GLOBAL")
		gj := strings.EqualFold(groups[j].Tag, "GLOBAL")
		if gi != gj {
			return !gi // Keep GLOBAL after primary selector groups.
		}
		return strings.ToLower(groups[i].Tag) < strings.ToLower(groups[j].Tag)
	})
	return groups, nil
}

// TestClashNodeDelay runs a single-node delay test against Clash API.
func (c *ProxyClient) TestClashNodeDelay(ctx context.Context, tag, testURL string, timeoutMs int) (int, error) {
	if c.ep.Mode != ControlModeClashAPI {
		return 0, errors.New("当前控制后端不是 Clash API")
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	u := fmt.Sprintf("%s/proxies/%s/delay?url=%s&timeout=%d",
		c.baseURL(),
		url.PathEscape(tag),
		url.QueryEscape(testURL),
		timeoutMs,
	)
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs+3000)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	c.applyAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("测速失败 (HTTP %d): %s", resp.StatusCode, readErrorSnippet(resp.Body))
	}
	var out struct {
		Delay int `json:"delay"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, fmt.Errorf("解析测速结果失败: %w", err)
	}
	if out.Delay <= 0 {
		return -1, errors.New("节点超时或无响应")
	}
	return out.Delay, nil
}

// TestClashGroupDelays concurrently tests tags with a bounded worker pool.
func (c *ProxyClient) TestClashGroupDelays(ctx context.Context, tags []string, testURL string, timeoutMs int, onResult func(tag string, delayMs int, err error)) {
	if len(tags) == 0 {
		return
	}
	workers := clashDelayWorkers
	if len(tags) < workers {
		workers = len(tags)
	}
	jobs := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for tag := range jobs {
				if ctx.Err() != nil {
					return
				}
				delay, err := c.TestClashNodeDelay(ctx, tag, testURL, timeoutMs)
				if onResult != nil && ctx.Err() == nil {
					onResult(tag, delay, err)
				}
			}
		}()
	}
	for _, tag := range tags {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		case jobs <- tag:
		}
	}
	close(jobs)
	wg.Wait()
}

func readErrorSnippet(r io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(r, 4096))
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return "无响应内容"
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &obj) == nil && strings.TrimSpace(obj.Message) != "" {
		return strings.TrimSpace(obj.Message)
	}
	return trimmed
}

// --- gRPC-Web framing helpers ---

func encodeGRPCWebFrame(flags byte, payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	frame[0] = flags
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

func readGRPCWebFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length > maxGRPCWebFrameBytes {
		return 0, nil, fmt.Errorf("gRPC-Web 帧过大: %d bytes", length)
	}
	if length == 0 {
		return hdr[0], nil, nil
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return hdr[0], buf, nil
}

func parseGRPCWebTrailers(raw []byte) error {
	var status, msg string
	lines := strings.Split(string(raw), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "grpc-status":
			status = strings.TrimSpace(v)
		case "grpc-message":
			msg = strings.TrimSpace(v)
		}
	}
	if status == "" || status == "0" {
		return nil
	}
	if decoded, err := url.PathUnescape(msg); err == nil && decoded != "" {
		msg = decoded
	}
	if msg == "" {
		return fmt.Errorf("gRPC 错误 (status=%s)", status)
	}
	return fmt.Errorf("gRPC 错误 (status=%s): %s", status, msg)
}

func checkGRPCHeaders(h http.Header) error {
	status := strings.TrimSpace(h.Get("Grpc-Status"))
	if status == "" || status == "0" {
		return nil
	}
	msg := strings.TrimSpace(h.Get("Grpc-Message"))
	if decoded, err := url.PathUnescape(msg); err == nil && decoded != "" {
		msg = decoded
	}
	if msg == "" {
		return fmt.Errorf("gRPC 错误 (status=%s)", status)
	}
	return fmt.Errorf("gRPC 错误 (status=%s): %s", status, msg)
}

// --- Minimal proto3 wire encoder/decoder for daemon.StartedService ---

func appendProtoString(dst []byte, fieldNum uint64, val string) []byte {
	if val == "" {
		return dst
	}
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func decodeGroupsMessage(data []byte) ([]ProxyGroup, error) {
	groups := make([]ProxyGroup, 0)
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return nil, errors.New("invalid varint tag in Groups")
		}
		data = data[n:]
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 1 && wireType == 2 {
			chunk, rest, err := readProtoBytes(data)
			if err != nil {
				return nil, err
			}
			data = rest
			g, err := decodeGroupMessage(chunk)
			if err != nil {
				return nil, err
			}
			groups = append(groups, g)
		} else {
			rest, err := skipProtoField(data, wireType)
			if err != nil {
				return nil, err
			}
			data = rest
		}
	}
	return groups, nil
}

func decodeGroupMessage(data []byte) (ProxyGroup, error) {
	var g ProxyGroup
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return g, errors.New("invalid varint tag in Group")
		}
		data = data[n:]
		fieldNum := tag >> 3
		wireType := tag & 7
		switch {
		case fieldNum == 1 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return g, err
			}
			g.Tag = string(b)
			data = rest
		case fieldNum == 2 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return g, err
			}
			g.Type = strings.ToLower(string(b))
			data = rest
		case fieldNum == 3 && wireType == 0:
			v, rest, err := readProtoVarint(data)
			if err != nil {
				return g, err
			}
			g.Selectable = v != 0
			data = rest
		case fieldNum == 4 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return g, err
			}
			g.Selected = string(b)
			data = rest
		case fieldNum == 6 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return g, err
			}
			data = rest
			item, err := decodeGroupItemMessage(b)
			if err != nil {
				return g, err
			}
			g.Items = append(g.Items, item)
		default:
			rest, err := skipProtoField(data, wireType)
			if err != nil {
				return g, err
			}
			data = rest
		}
	}
	return g, nil
}

func decodeGroupItemMessage(data []byte) (ProxyItem, error) {
	var item ProxyItem
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return item, errors.New("invalid varint tag in GroupItem")
		}
		data = data[n:]
		fieldNum := tag >> 3
		wireType := tag & 7
		switch {
		case fieldNum == 1 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return item, err
			}
			item.Tag = string(b)
			data = rest
		case fieldNum == 2 && wireType == 2:
			b, rest, err := readProtoBytes(data)
			if err != nil {
				return item, err
			}
			item.Type = strings.ToLower(string(b))
			data = rest
		case fieldNum == 3 && wireType == 0:
			v, rest, err := readProtoVarint(data)
			if err != nil {
				return item, err
			}
			ts := int64(v)
			if ts > 1_000_000_000_000 {
				item.DelayTime = time.UnixMilli(ts)
			} else if ts > 0 {
				item.DelayTime = time.Unix(ts, 0)
			}
			data = rest
		case fieldNum == 4 && wireType == 0:
			v, rest, err := readProtoVarint(data)
			if err != nil {
				return item, err
			}
			item.DelayMs = int(int32(v))
			data = rest
		default:
			rest, err := skipProtoField(data, wireType)
			if err != nil {
				return item, err
			}
			data = rest
		}
	}
	return item, nil
}

func readProtoVarint(data []byte) (uint64, []byte, error) {
	v, n := binary.Uvarint(data)
	if n <= 0 {
		return 0, nil, errors.New("invalid protobuf varint")
	}
	return v, data[n:], nil
}

func readProtoBytes(data []byte) ([]byte, []byte, error) {
	length, rest, err := readProtoVarint(data)
	if err != nil {
		return nil, nil, err
	}
	if length > uint64(len(rest)) {
		return nil, nil, errors.New("truncated protobuf length-delimited field")
	}
	return rest[:length], rest[length:], nil
}

func skipProtoField(data []byte, wireType uint64) ([]byte, error) {
	switch wireType {
	case 0:
		_, rest, err := readProtoVarint(data)
		return rest, err
	case 1:
		if len(data) < 8 {
			return nil, errors.New("truncated protobuf 64-bit field")
		}
		return data[8:], nil
	case 2:
		_, rest, err := readProtoBytes(data)
		return rest, err
	case 5:
		if len(data) < 4 {
			return nil, errors.New("truncated protobuf 32-bit field")
		}
		return data[4:], nil
	default:
		return nil, fmt.Errorf("unsupported protobuf wire type %d", wireType)
	}
}
