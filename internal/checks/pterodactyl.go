package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// PterodactylConfig is the configuration for a Pterodactyl panel check.
type PterodactylConfig struct {
	PanelURL          string   `json:"panel_url"`
	ClientAPIKey      string   `json:"client_api_key"`
	ApplicationAPIKey string   `json:"application_api_key"`
	Servers           []string `json:"servers"` // "all" or server identifiers
	DegradedLatencyMs int      `json:"degraded_latency_ms"`
}

type pterodactylChecker struct{}

// NewPterodactylChecker returns a Pterodactyl checker.
func NewPterodactylChecker() Checker { return &pterodactylChecker{} }

func (p *pterodactylChecker) Type() string { return "pterodactyl" }

func (p *pterodactylChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"required": ["panel_url", "client_api_key"],
		"properties": {
			"panel_url": {"type": "string", "format": "uri"},
			"client_api_key": {"type": "string"},
			"application_api_key": {"type": "string"},
			"servers": {"type": "array", "items": {"type": "string"}, "default": ["all"]},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (p *pterodactylChecker) Validate(cfg json.RawMessage) error {
	var c PterodactylConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.PanelURL == "" {
		return fmt.Errorf("panel_url is required")
	}
	if c.ClientAPIKey == "" {
		return fmt.Errorf("client_api_key is required")
	}
	return nil
}

// PteroServerInfo holds per-server state from the API.
type PteroServerInfo struct {
	Identifier string `json:"identifier"`
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	State      string `json:"current_state"`
}

type pteroResourceStats struct {
	CPUAbsolute float64 `json:"cpu_absolute"`
	MemoryBytes int64   `json:"memory_bytes"`
	MemoryLimit int64   `json:"memory_limit_bytes"`
	DiskBytes   int64   `json:"disk_bytes"`
	NetworkRx   int64   `json:"network_rx_bytes"`
	NetworkTx   int64   `json:"network_tx_bytes"`
	Uptime      int64   `json:"uptime"`
	State       string  `json:"current_state"`
}

func (p *pterodactylChecker) Check(ctx context.Context, t Target) Result {
	var cfg PterodactylConfig
	cfg.Servers = []string{"all"}
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	client := &http.Client{Timeout: time.Duration(t.TimeoutS) * time.Second}

	// Check panel health
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, "GET", cfg.PanelURL+"/api/client", nil)
	if err != nil {
		return Result{Status: StatusDown, Error: "build request: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.ClientAPIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	panelLatency := time.Since(start)
	if err != nil {
		return Result{Status: StatusDown, Error: "panel request: " + err.Error(),
			Metrics: map[string]float64{"latency_ms": float64(panelLatency.Milliseconds())}}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Result{Status: StatusDown,
			Error:   fmt.Sprintf("panel returned HTTP %d", resp.StatusCode),
			Metrics: map[string]float64{"latency_ms": float64(panelLatency.Milliseconds())}}
	}

	metrics := map[string]float64{
		"latency_ms": float64(panelLatency.Milliseconds()),
	}
	info := map[string]any{}

	// Get server list
	serversReq, _ := http.NewRequestWithContext(ctx, "GET", cfg.PanelURL+"/api/client?include=egg,subusers", nil)
	serversReq.Header.Set("Authorization", "Bearer "+cfg.ClientAPIKey)
	serversReq.Header.Set("Accept", "application/json")

	children := make(map[string]ChildResult)
	var serverList struct {
		Data []struct {
			Attributes PteroServerInfo `json:"attributes"`
		} `json:"data"`
	}

	serversResp, err := client.Do(serversReq)
	if err == nil && serversResp.StatusCode == http.StatusOK {
		defer serversResp.Body.Close()
		if json.NewDecoder(serversResp.Body).Decode(&serverList) == nil {
			serverStates := make(map[string]string)
			for _, srv := range serverList.Data {
				serverStates[srv.Attributes.Identifier] = srv.Attributes.State
				// Fetch resource stats for this server
				childSlug := "ptero-" + strings.ToLower(srv.Attributes.Identifier)
				childResult := p.fetchServerResources(ctx, client, cfg, srv.Attributes)
				childResult.Name = srv.Attributes.Name
				children[childSlug] = childResult
			}
			info["server_states"] = serverStates
		}
	}

	status := StatusUp
	if cfg.DegradedLatencyMs > 0 && panelLatency >= time.Duration(cfg.DegradedLatencyMs)*time.Millisecond {
		status = StatusDegraded
	}

	return Result{
		Status:   status,
		Latency:  panelLatency,
		Metrics:  metrics,
		Info:     info,
		Children: children,
	}
}

// fetchServerResources fetches resource stats for a single pterodactyl server.
func (p *pterodactylChecker) fetchServerResources(ctx context.Context, client *http.Client, cfg PterodactylConfig, srv PteroServerInfo) ChildResult {
	url := cfg.PanelURL + "/api/client/servers/" + srv.Identifier + "/resources"
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return ChildResult{Status: StatusDown, Info: map[string]any{"error": err.Error()}}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.ClientAPIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return ChildResult{Status: StatusDown, Info: map[string]any{"error": err.Error()}}
	}
	defer resp.Body.Close()

	var res struct {
		Attributes struct {
			CurrentState string `json:"current_state"`
			Resources    struct {
				CPUAbsolute float64 `json:"cpu_absolute"`
				MemoryBytes int64   `json:"memory_bytes"`
				DiskBytes   int64   `json:"disk_bytes"`
				NetworkRx   int64   `json:"network_rx_bytes"`
				NetworkTx   int64   `json:"network_tx_bytes"`
				Uptime      int64   `json:"uptime"`
			} `json:"resources"`
		} `json:"attributes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return ChildResult{Status: StatusDown, Info: map[string]any{"error": "decode: " + err.Error()}}
	}

	a := res.Attributes
	r := a.Resources

	// Determine server memory limit from server attributes (not in resources endpoint)
	childStatus := StatusUp
	switch a.CurrentState {
	case "offline", "stopping":
		childStatus = StatusDown
	case "starting":
		childStatus = StatusDegraded
	}

	return ChildResult{
		Status: childStatus,
		Metrics: map[string]float64{
			"cpu_pct":      r.CPUAbsolute,
			"mem_bytes":    float64(r.MemoryBytes),
			"disk_bytes":   float64(r.DiskBytes),
			"net_rx_bytes": float64(r.NetworkRx),
			"net_tx_bytes": float64(r.NetworkTx),
			"uptime_s":     float64(r.Uptime / 1000), // uptime is in ms
		},
		Info: map[string]any{"state": a.CurrentState},
	}
}
