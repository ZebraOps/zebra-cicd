package service

import (
	"fmt"
	"strconv"
	"strings"
)

// HostMetrics 主机指标（走 SSH 采集，不需要在目标机装 agent）
type HostMetrics struct {
	OS            string  `json:"os"`
	UptimeSec     int64   `json:"uptime_sec"`
	Uptime        string  `json:"uptime"`
	Cores         int     `json:"cores"`
	Load1         float64 `json:"load1"`
	Load5         float64 `json:"load5"`
	Load15        float64 `json:"load15"`
	MemTotalBytes int64   `json:"mem_total_bytes"`
	MemUsedBytes  int64   `json:"mem_used_bytes"`
	MemAvailBytes int64   `json:"mem_avail_bytes"`
	DiskTotalBytes int64  `json:"disk_total_bytes"`
	DiskUsedBytes  int64  `json:"disk_used_bytes"`
	DiskFreeBytes  int64  `json:"disk_free_bytes"`
	CPUUsagePct    float64 `json:"cpu_usage_pct"` // 两次采样 /proc/stat 算出，瞬时值
	ContainerCount int     `json:"container_count"`
	Error          string  `json:"error,omitempty"`
}

// 一条命令取全部指标，避免多次建连。
// CPU 使用率用 /proc/stat 两次采样（间隔 0.3 秒）算，loadavg 只是排队长度，不是使用率。
const hostMetricsScript = `LANG=C; set -e
echo "OS=$(uname -sr)"
echo "UP=$(cut -d. -f1 /proc/uptime)"
echo "CORES=$(nproc)"
echo "LOAD=$(cut -d' ' -f1-3 /proc/loadavg)"
echo "MEM=$(free -b | awk '/^Mem:/{print $2" "$3" "$7}')"
echo "DISK=$(df -B1 / | awk 'NR==2{print $2" "$3" "$4}')"
S1=$(awk '/^cpu /{t=0; for(i=2;i<=NF;i++) t+=$i; print t" "$5}' /proc/stat)
sleep 0.3
S2=$(awk '/^cpu /{t=0; for(i=2;i<=NF;i++) t+=$i; print t" "$5}' /proc/stat)
echo "CPU_SAMPLE=$S1|$S2"
echo "CONTAINERS=$(docker ps -aq 2>/dev/null | wc -l || echo 0)"`

// HostMetrics 采集主机 CPU / 内存 / 磁盘 / 负载 / uptime
func (s *ServerService) HostMetrics(serverID uint) (*HostMetrics, error) {
	server, err := s.serverRepo.GetByID(serverID)
	if err != nil {
		return nil, fmt.Errorf("服务器不存在: %w", err)
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败: %w", err)
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	out, err := session.Output(hostMetricsScript)
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("采集失败: %w", err)
	}

	m := &HostMetrics{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "OS":
			m.OS = val
		case "UP":
			m.UptimeSec, _ = strconv.ParseInt(val, 10, 64)
			m.Uptime = humanUptime(m.UptimeSec)
		case "CORES":
			m.Cores, _ = strconv.Atoi(val)
		case "LOAD":
			parts := strings.Fields(val)
			if len(parts) == 3 {
				m.Load1, _ = strconv.ParseFloat(parts[0], 64)
				m.Load5, _ = strconv.ParseFloat(parts[1], 64)
				m.Load15, _ = strconv.ParseFloat(parts[2], 64)
			}
		case "MEM":
			parts := strings.Fields(val)
			if len(parts) == 3 {
				m.MemTotalBytes, _ = strconv.ParseInt(parts[0], 10, 64)
				m.MemUsedBytes, _ = strconv.ParseInt(parts[1], 10, 64)
				m.MemAvailBytes, _ = strconv.ParseInt(parts[2], 10, 64)
			}
		case "DISK":
			parts := strings.Fields(val)
			if len(parts) == 3 {
				m.DiskTotalBytes, _ = strconv.ParseInt(parts[0], 10, 64)
				m.DiskUsedBytes, _ = strconv.ParseInt(parts[1], 10, 64)
				m.DiskFreeBytes, _ = strconv.ParseInt(parts[2], 10, 64)
			}
		case "CONTAINERS":
			m.ContainerCount, _ = strconv.Atoi(strings.TrimSpace(val))
		case "CPU_SAMPLE":
			if pct, ok := cpuPctFromSamples(val); ok {
				m.CPUUsagePct = pct
			}
		}
	}
	return m, nil
}

// cpuPctFromSamples 输入 "total1 idle1|total2 idle2" → 使用率百分比
func cpuPctFromSamples(v string) (float64, bool) {
	parts := strings.Split(v, "|")
	if len(parts) != 2 {
		return 0, false
	}
	a := strings.Fields(parts[0])
	b := strings.Fields(parts[1])
	if len(a) != 2 || len(b) != 2 {
		return 0, false
	}
	t1, _ := strconv.ParseFloat(a[0], 64)
	i1, _ := strconv.ParseFloat(a[1], 64)
	t2, _ := strconv.ParseFloat(b[0], 64)
	i2, _ := strconv.ParseFloat(b[1], 64)
	dt, di := t2-t1, i2-i1
	if dt <= 0 {
		return 0, false
	}
	pct := (dt - di) / dt * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return float64(int(pct*10)) / 10, true
}

func humanUptime(sec int64) string {
	if sec <= 0 {
		return "-"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%d 天 %d 小时", d, h)
	}
	if h > 0 {
		return fmt.Sprintf("%d 小时 %d 分", h, m)
	}
	return fmt.Sprintf("%d 分", m)
}
