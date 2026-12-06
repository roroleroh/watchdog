package checks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// MySQLConfig is the configuration for a MySQL check.
type MySQLConfig struct {
	DSN               string `json:"dsn"`
	Host              string `json:"host"`
	Port              int    `json:"port"`
	User              string `json:"user"`
	Password          string `json:"password"`
	DB                string `json:"db"`
	Query             string `json:"query"`
	Expect            string `json:"expect"`
	DegradedLatencyMs int    `json:"degraded_latency_ms"`
}

type mysqlChecker struct{}

// NewMySQLChecker returns a MySQL checker.
func NewMySQLChecker() Checker { return &mysqlChecker{} }

func (m *mysqlChecker) Type() string { return "mysql" }

func (m *mysqlChecker) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"dsn": {"type": "string"},
			"host": {"type": "string"},
			"port": {"type": "integer", "default": 3306},
			"user": {"type": "string"},
			"password": {"type": "string"},
			"db": {"type": "string"},
			"query": {"type": "string"},
			"expect": {"type": "string"},
			"degraded_latency_ms": {"type": "integer"}
		}
	}`)
}

func (m *mysqlChecker) Validate(cfg json.RawMessage) error {
	var c MySQLConfig
	if err := json.Unmarshal(cfg, &c); err != nil {
		return err
	}
	if c.DSN == "" && c.Host == "" {
		return fmt.Errorf("either dsn or host is required")
	}
	return nil
}

func (m *mysqlChecker) Check(ctx context.Context, t Target) Result {
	var cfg MySQLConfig
	cfg.Port = 3306
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return Result{Status: StatusDown, Error: "invalid config: " + err.Error()}
	}

	dsn := cfg.DSN
	if dsn == "" {
		host := cfg.Host
		if cfg.Port > 0 {
			host = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
		}
		mc := mysql.Config{
			User:   cfg.User,
			Passwd: cfg.Password,
			Net:    "tcp",
			Addr:   host,
			DBName: cfg.DB,
		}
		dsn = mc.FormatDSN()
	}

	connectStart := time.Now()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return Result{Status: StatusDown, Error: "open: " + err.Error()}
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(time.Duration(t.TimeoutS) * time.Second)
	defer db.Close()

	pingStart := time.Now()
	if err := db.PingContext(ctx); err != nil {
		return Result{
			Status: StatusDown,
			Error:  "ping: " + err.Error(),
			Metrics: map[string]float64{
				"connect_ms": float64(time.Since(connectStart).Milliseconds()),
			},
		}
	}
	pingMs := float64(time.Since(pingStart).Milliseconds())
	connectMs := float64(pingStart.Sub(connectStart).Milliseconds())

	metrics := map[string]float64{
		"connect_ms": connectMs,
		"ping_ms":    pingMs,
	}
	info := map[string]any{}

	// Gather server stats
	type statusVar struct{ name, val string }
	rows, err := db.QueryContext(ctx, `SHOW GLOBAL STATUS WHERE Variable_name IN (
		'Threads_connected','Threads_running','Max_used_connections','Uptime',
		'Slow_queries','Questions','read_only'
	)`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var name, val string
			rows.Scan(&name, &val) //nolint:errcheck
			switch strings.ToLower(name) {
			case "threads_connected":
				metrics["threads_connected"] = parseFloat(val)
			case "threads_running":
				metrics["threads_running"] = parseFloat(val)
			case "uptime":
				metrics["uptime_s"] = parseFloat(val)
			case "slow_queries":
				metrics["slow_queries"] = parseFloat(val)
			}
		}
	}

	// Max connections
	var maxConns float64
	db.QueryRowContext(ctx, `SELECT @@max_connections`).Scan(&maxConns) //nolint:errcheck
	if maxConns > 0 {
		metrics["max_connections"] = maxConns
		if tc, ok := metrics["threads_connected"]; ok {
			metrics["conn_usage_pct"] = tc / maxConns * 100
		}
	}

	// Version
	var version string
	db.QueryRowContext(ctx, `SELECT VERSION()`).Scan(&version) //nolint:errcheck
	if version != "" {
		info["version"] = version
	}

	// Read-only
	var readOnly string
	db.QueryRowContext(ctx, `SELECT @@read_only`).Scan(&readOnly) //nolint:errcheck
	info["read_only"] = readOnly == "1"

	// Replica lag
	rows2, err := db.QueryContext(ctx, `SHOW SLAVE STATUS`)
	if err == nil && rows2 != nil {
		defer rows2.Close()
		cols, _ := rows2.Columns()
		if len(cols) > 0 && rows2.Next() {
			vals := make([]interface{}, len(cols))
			ptrs := make([]interface{}, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows2.Scan(ptrs...) //nolint:errcheck
			for i, col := range cols {
				if strings.EqualFold(col, "Seconds_Behind_Master") {
					if v, ok := vals[i].([]byte); ok {
						metrics["replica_lag_s"] = parseFloat(string(v))
					}
				}
			}
		}
	}

	// Optional query
	if cfg.Query != "" {
		qStart := time.Now()
		var result string
		err := db.QueryRowContext(ctx, cfg.Query).Scan(&result)
		metrics["query_ms"] = float64(time.Since(qStart).Milliseconds())
		if err != nil {
			return Result{Status: StatusDown, Error: "query: " + err.Error(), Metrics: metrics, Info: info}
		}
		if cfg.Expect != "" && !strings.Contains(result, cfg.Expect) {
			return Result{
				Status:  StatusDown,
				Error:   fmt.Sprintf("query result %q does not match expect %q", result, cfg.Expect),
				Metrics: metrics,
				Info:    info,
			}
		}
	}

	status := StatusUp
	if cfg.DegradedLatencyMs > 0 && pingMs >= float64(cfg.DegradedLatencyMs) {
		status = StatusDegraded
	}

	return Result{
		Status:  status,
		Latency: time.Since(connectStart),
		Metrics: metrics,
		Info:    info,
	}
}

func parseFloat(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}
