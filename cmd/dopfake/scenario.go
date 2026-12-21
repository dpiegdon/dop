package main

import (
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

const (
	kib = 1 << 10
	mib = 1 << 20
	gib = 1 << 30
)

// Host shape.
const (
	hostCPUs     = 8
	hostMemTotal = 16 * gib
	// hostBaseCPU is the load outside any container, in cores.
	hostBaseCPU = 0.35
	// hostBaseMem is memory used outside containers (kernel, system daemons).
	hostBaseMem = 1800 * mib
	// hostPageCache is reclaimable page cache counted in MemAvailable but
	// not in MemFree.
	hostPageCache = 3 * gib
)

// Worker lifecycle timing.
const (
	workerRunFor  = 20 * time.Second
	workerDownFor = 5 * time.Second
)

const (
	// healthFlipEvery is how often a HealthFlips container changes between
	// healthy and unhealthy.
	healthFlipEvery = 30 * time.Second
	// pullAfter is when pulledImage arrives, counted from program start.
	pullAfter = 10 * time.Second
)

// spec describes one container of the scenario and how it behaves.
type spec struct {
	Name, Image             string
	Project, Service, Index string // compose labels; Project "" = standalone
	State                   string
	Health                  string
	ExitCode                int
	Up                      time.Duration // uptime at program start
	RestartCount            int
	NetworkMode             string
	// Cgroupfs selects the /docker/<id> cgroup layout instead of the
	// systemd /system.slice/docker-<id>.scope one.
	Cgroupfs bool
	// Lifecycle makes the container die and restart periodically.
	Lifecycle bool
	// HealthFlips makes the health status change periodically.
	HealthFlips bool

	// ImageKey is the key of the image the container runs, if that is not
	// the one its reference Image points at any more.
	ImageKey      string
	Env           []string
	Ports         []fakedocker.Port
	Mounts        []fakedocker.Mount
	Nets          []attachment
	RestartPolicy string
	TTY           bool

	CPU      float64 // mean usage in cores
	CPUSwing float64 // amplitude of the slow sine wave, in cores
	CPULimit float64 // cores; 0 = no limit
	// SysShare is the fraction of CPU time spent in the kernel.
	SysShare float64

	Mem      float64 // mean working set in bytes (current minus inactive_file)
	MemSwing float64
	MemFile  float64 // page cache charged to the cgroup
	MemLimit float64 // bytes; 0 = no limit
	// MemMaxEvents and OOMKills seed memory.events.
	MemMaxEvents, OOMKills uint64

	Pids      uint64
	PidsLimit uint64 // 0 = no limit

	ReadBps, WriteBps float64 // disk throughput
	RxBps, TxBps      float64 // network throughput

	// Procs are the container's processes while it runs, init first.
	Procs []procSpec
	// Cmd is the command as configured, for images whose entrypoint script
	// or changed process title makes it differ from init's; nil means it is
	// that of the first process.
	Cmd []string
	// NestProcs puts all processes but init in a child cgroup.
	NestProcs bool
}

// attachment connects a container to a network of the scenario. The
// container's traffic is split between its networks, see netShare.
type attachment struct {
	Network, IP string
}

// networkSpec describes one network of the scenario.
type networkSpec struct {
	Name, Driver    string
	Project         string // compose project; "" = none
	Subnet, Gateway string
	Internal        bool
	Age             time.Duration // at program start
}

// volumeSpec describes one volume of the scenario.
type volumeSpec struct {
	Name    string
	Project string // compose project; "" = none
	Size    float64
	GrowBps float64
	Age     time.Duration
}

// imageSpec describes one image of the scenario.
type imageSpec struct {
	Key  string // identifies the image within the scenario
	Tags []string
	Size int64
	Age  time.Duration
}

const day = 24 * time.Hour

var networks = []networkSpec{
	{Name: "bridge", Driver: "bridge", Subnet: "172.17.0.0/16", Gateway: "172.17.0.1", Age: 13 * day},
	{Name: "host", Driver: "host", Age: 90 * day},
	{Name: "none", Driver: "null", Age: 90 * day},
	{Name: "shop_default", Driver: "bridge", Project: "shop", Subnet: "172.18.0.0/16", Gateway: "172.18.0.1", Age: 30 * day},
	{Name: "shop_backend", Driver: "bridge", Project: "shop", Subnet: "172.19.0.0/16", Gateway: "172.19.0.1", Internal: true, Age: 30 * day},
	{Name: "monitoring_default", Driver: "bridge", Project: "monitoring", Subnet: "172.20.0.0/16", Gateway: "172.20.0.1", Age: 41 * day},
	{Name: "batch_default", Driver: "bridge", Project: "batch", Subnet: "172.21.0.0/16", Gateway: "172.21.0.1", Age: 5 * day},
	{Name: "old-experiment", Driver: "bridge", Subnet: "192.168.96.0/20", Gateway: "192.168.96.1", Age: 75 * day},
}

var volumes = []volumeSpec{
	{Name: "shop_db-data", Project: "shop", Size: 640 * mib, GrowBps: 200 * kib, Age: 30 * day},
	{Name: "shop_cache-data", Project: "shop", Size: 12 * mib, Age: 30 * day},
	{Name: "monitoring_prometheus-data", Project: "monitoring", Size: 3.4 * gib, Age: 41 * day},
	{Name: "monitoring_grafana-data", Project: "monitoring", Size: 48 * mib, Age: 41 * day},
	{Name: "registry-data", Size: 7.9 * gib, Age: 60 * day},
	{Name: "old-pgdata", Size: 1.1 * gib, Age: 120 * day}, // unused
}

var images = []imageSpec{
	{Key: "nginx", Tags: []string{"nginx:1.27"}, Size: 192 * mib, Age: 2 * day},
	// The image nginx:1.27 pointed at before; shop-web-2 still runs it.
	{Key: "nginx-old", Size: 188 * mib, Age: 45 * day},
	{Key: "postgres", Tags: []string{"postgres:16"}, Size: 432 * mib, Age: 33 * day},
	{Key: "redis", Tags: []string{"redis:7"}, Size: 117 * mib, Age: 38 * day},
	{Key: "worker", Tags: []string{"shop-worker:latest"}, Size: 241 * mib, Age: 3 * day},
	{Key: "prometheus", Tags: []string{"prom/prometheus:v2.53.0"}, Size: 273 * mib, Age: 180 * day},
	{Key: "grafana", Tags: []string{"grafana/grafana:11.1.0"}, Size: 453 * mib, Age: 175 * day},
	{Key: "node-exporter", Tags: []string{"prom/node-exporter:v1.8.1"}, Size: 23 * mib, Age: 210 * day},
	{Key: "registry", Tags: []string{"registry:2"}, Size: 25 * mib, Age: 400 * day},
	{Key: "alpine", Tags: []string{"alpine:3.20"}, Size: 8 * mib, Age: 95 * day},
	// Left over from an earlier build of shop-worker.
	{Key: "worker-old", Size: 239 * mib, Age: 9 * day},
	{Key: "golang", Tags: []string{"golang:1.23"}, Size: 838 * mib, Age: 70 * day}, // unused
}

// pulledImage appears pullAfter after program start.
var pulledImage = imageSpec{Key: "busybox", Tags: []string{"busybox:1.36"}, Size: 4 * mib, Age: 60 * day}

// volume returns the mount of a named volume.
func volume(name, dest string) fakedocker.Mount {
	return fakedocker.Mount{Type: "volume", Name: name, Source: mountpoint(name), Destination: dest, RW: true}
}

func bind(source, dest string, rw bool) fakedocker.Mount {
	return fakedocker.Mount{Type: "bind", Source: source, Destination: dest, RW: rw}
}

func tmpfs(dest string) fakedocker.Mount {
	return fakedocker.Mount{Type: "tmpfs", Destination: dest, RW: true}
}

// tcp returns a TCP port. hostPort 0 means exposed but not published.
func tcp(port int, hostIP string, hostPort int) fakedocker.Port {
	return fakedocker.Port{ContainerPort: port, Proto: "tcp", HostIP: hostIP, HostPort: hostPort}
}

func compose(project, service, index string) map[string]string {
	return map[string]string{
		docker.LabelProject: project,
		docker.LabelService: service,
		docker.LabelNumber:  index,
	}
}

// scenario is the simulated host's container set.
var scenario = []spec{
	{
		Name: "shop-web-1", Image: "nginx:1.27", Project: "shop", Service: "web", Index: "1",
		State: "running", Health: "healthy", Up: 3*time.Hour + 12*time.Minute,
		CPU: 0.55, CPUSwing: 0.15, CPULimit: 2, SysShare: 0.15,
		Mem: 380 * mib, MemSwing: 40 * mib, MemFile: 60 * mib, MemLimit: 1 * gib,
		Pids: 23, ReadBps: 2 * kib, WriteBps: 15 * kib, RxBps: 450 * kib, TxBps: 1.8 * mib,
		Procs: []procSpec{
			{NSpid: 1, UID: 0, Args: []string{"nginx: master process nginx -g daemon off;"}, CPU: 0.01, Mem: 0.06, IO: 0.02, Threads: 1},
			{NSpid: 7, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.4, Mem: 0.26, IO: 0.3},
			{NSpid: 8, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.3, Mem: 0.25, IO: 0.28},
			{NSpid: 9, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.19, Mem: 0.22, IO: 0.2},
			{NSpid: 10, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.1, Mem: 0.21, IO: 0.2},
		},
		Cmd:   []string{"/docker-entrypoint.sh", "nginx", "-g", "daemon off;"},
		Env:   []string{"NGINX_VERSION=1.27.3", "NGINX_HOST=shop.example.com", "BACKEND_API_KEY=k-51f0c2a9d7"},
		Ports: []fakedocker.Port{tcp(80, "0.0.0.0", 8080), tcp(443, "0.0.0.0", 8443)},
		Mounts: []fakedocker.Mount{
			bind("/srv/shop/nginx.conf", "/etc/nginx/nginx.conf", false),
			tmpfs("/var/cache/nginx"),
		},
		Nets:          []attachment{{"shop_default", "172.18.0.2"}, {"shop_backend", "172.19.0.2"}},
		RestartPolicy: "unless-stopped",
	},
	{
		Name: "shop-web-2", Image: "nginx:1.27", Project: "shop", Service: "web", Index: "2",
		State: "running", Health: "healthy", Up: 3*time.Hour + 11*time.Minute,
		CPU: 0.50, CPUSwing: 0.18, CPULimit: 2, SysShare: 0.15,
		Mem: 410 * mib, MemSwing: 35 * mib, MemFile: 55 * mib, MemLimit: 1 * gib,
		Pids: 21, ReadBps: 1 * kib, WriteBps: 12 * kib, RxBps: 420 * kib, TxBps: 1.6 * mib,
		Procs: []procSpec{
			{NSpid: 1, UID: 0, Args: []string{"nginx: master process nginx -g daemon off;"}, CPU: 0.01, Mem: 0.06, IO: 0.02, Threads: 1},
			{NSpid: 7, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.45, Mem: 0.34, IO: 0.4},
			{NSpid: 8, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.34, Mem: 0.31, IO: 0.33},
			{NSpid: 9, UID: 101, Args: []string{"nginx: worker process"}, CPU: 0.2, Mem: 0.29, IO: 0.25},
		},
		ImageKey: "nginx-old",
		Cmd:      []string{"/docker-entrypoint.sh", "nginx", "-g", "daemon off;"},
		Env:      []string{"NGINX_VERSION=1.27.1", "NGINX_HOST=shop.example.com", "BACKEND_API_KEY=k-51f0c2a9d7"},
		Ports:    []fakedocker.Port{tcp(80, "0.0.0.0", 8081), tcp(443, "0.0.0.0", 8444)},
		Mounts: []fakedocker.Mount{
			bind("/srv/shop/nginx.conf", "/etc/nginx/nginx.conf", false),
			tmpfs("/var/cache/nginx"),
		},
		Nets:          []attachment{{"shop_default", "172.18.0.3"}, {"shop_backend", "172.19.0.3"}},
		RestartPolicy: "unless-stopped",
	},
	{
		Name: "shop-db-1", Image: "postgres:16", Project: "shop", Service: "db", Index: "1",
		State: "running", Health: "healthy", Up: 2*24*time.Hour + 5*time.Hour,
		CPU: 0.85, CPUSwing: 0.25, SysShare: 0.3,
		Mem: 0.9 * 1.5 * gib, MemSwing: 15 * mib, MemFile: 90 * mib, MemLimit: 1.5 * gib,
		MemMaxEvents: 41, OOMKills: 2, NestProcs: true,
		Pids: 34, ReadBps: 1.2 * mib, WriteBps: 14 * mib, RxBps: 900 * kib, TxBps: 650 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 999, Args: []string{"postgres"}, CPU: 0.02, Mem: 0.1, IO: 0.02, Threads: 1},
			{NSpid: 27, UID: 999, Args: []string{"postgres: checkpointer"}, CPU: 0.06, Mem: 0.22, IO: 0.45, Threads: 1},
			{NSpid: 29, UID: 999, Args: []string{"postgres: walwriter"}, CPU: 0.05, Mem: 0.05, IO: 0.25, Threads: 1},
			{NSpid: 30, UID: 999, Args: []string{"postgres: autovacuum launcher"}, CPU: 0.01, Mem: 0.03, IO: 0.01, Threads: 1},
			{NSpid: 41, UID: 999, Args: []string{"postgres: app shop 10.0.0.5(51234) idle"}, CPU: 0.4, Mem: 0.25, IO: 0.12},
			{NSpid: 42, UID: 999, Args: []string{"postgres: app shop 10.0.0.5(51240) idle"}, CPU: 0.28, Mem: 0.2, IO: 0.09},
			{NSpid: 58, UID: 999, Args: []string{"postgres: app shop 10.0.0.6(40112) SELECT"}, Comm: "pg worker (1)", CPU: 0.18, Mem: 0.15, IO: 0.06},
		},
		Cmd:           []string{"docker-entrypoint.sh", "postgres"},
		Env:           []string{"POSTGRES_USER=app", "POSTGRES_PASSWORD=s3cret", "POSTGRES_DB=shop", "PGDATA=/var/lib/postgresql/data", "PG_MAJOR=16"},
		Ports:         []fakedocker.Port{tcp(5432, "", 0)},
		Mounts:        []fakedocker.Mount{volume("shop_db-data", "/var/lib/postgresql/data")},
		Nets:          []attachment{{"shop_backend", "172.19.0.4"}},
		RestartPolicy: "unless-stopped",
	},
	{
		Name: "shop-worker-1", Image: "shop-worker:latest", Project: "shop", Service: "worker", Index: "1",
		State: "running", Up: 4 * time.Minute, RestartCount: 7, Lifecycle: true,
		// Demand exceeds the quota, so usage stays pinned at it.
		CPU: 0.65, CPULimit: 0.5, SysShare: 0.05,
		Mem: 150 * mib, MemSwing: 20 * mib, MemFile: 10 * mib,
		Pids: 61, PidsLimit: 100, WriteBps: 40 * kib, RxBps: 30 * kib, TxBps: 25 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 1000, Args: []string{"python", "worker.py", "--queue", "default"}, CPU: 0.04, Mem: 0.2, IO: 0.1, Threads: 1},
			{NSpid: 7, UID: 1000, Args: []string{"python", "worker.py", "--queue", "default"}, CPU: 0.52, Mem: 0.42, IO: 0.5},
			{NSpid: 8, UID: 1000, Args: []string{"python", "worker.py", "--queue", "default"}, CPU: 0.44, Mem: 0.38, IO: 0.4},
		},
		Env:           []string{"PYTHONUNBUFFERED=1", "QUEUE=default", "DATABASE_URL=postgres://app:s3cret@db:5432/shop", "SECRET_KEY=9f8b1c44e0"},
		Mounts:        []fakedocker.Mount{tmpfs("/tmp")},
		Nets:          []attachment{{"shop_backend", "172.19.0.6"}},
		RestartPolicy: "unless-stopped",
	},
	{
		Name: "shop-cache-1", Image: "redis:7", Project: "shop", Service: "cache", Index: "1",
		State: "running", Up: 2*24*time.Hour + 5*time.Hour,
		CPU: 0.03, CPUSwing: 0.01, SysShare: 0.4,
		Mem: 48 * mib, MemSwing: 2 * mib, MemFile: 4 * mib,
		Pids: 6, WriteBps: 3 * kib, RxBps: 120 * kib, TxBps: 380 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 999, Args: []string{"redis-server *:6379"}, CPU: 1, Mem: 1, IO: 1},
		},
		Cmd:           []string{"docker-entrypoint.sh", "redis-server"},
		Env:           []string{"REDIS_VERSION=7.4.0"},
		Ports:         []fakedocker.Port{tcp(6379, "", 0)},
		Mounts:        []fakedocker.Mount{volume("shop_cache-data", "/data")},
		Nets:          []attachment{{"shop_backend", "172.19.0.5"}},
		RestartPolicy: "unless-stopped",
	},
	{
		Name: "monitoring-prometheus-1", Image: "prom/prometheus:v2.53.0",
		Project: "monitoring", Service: "prometheus", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour,
		CPU: 0.12, CPUSwing: 0.05, SysShare: 0.1,
		Mem: 620 * mib, MemSwing: 30 * mib, MemFile: 300 * mib,
		Pids: 14, ReadBps: 50 * kib, WriteBps: 600 * kib, RxBps: 200 * kib, TxBps: 40 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 65534, Args: []string{"/bin/prometheus", "--config.file=/etc/prometheus/prometheus.yml", "--storage.tsdb.path=/prometheus", "--storage.tsdb.retention.time=30d"}, CPU: 1, Mem: 1, IO: 1},
		},
		Ports: []fakedocker.Port{tcp(9090, "127.0.0.1", 9090)},
		Mounts: []fakedocker.Mount{
			bind("/srv/monitoring/prometheus.yml", "/etc/prometheus/prometheus.yml", false),
			volume("monitoring_prometheus-data", "/prometheus"),
		},
		Nets:          []attachment{{"monitoring_default", "172.20.0.2"}},
		RestartPolicy: "always",
	},
	{
		Name: "monitoring-grafana-1", Image: "grafana/grafana:11.1.0",
		Project: "monitoring", Service: "grafana", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour,
		CPU: 0.02, CPUSwing: 0.01, SysShare: 0.2,
		Mem: 140 * mib, MemSwing: 10 * mib, MemFile: 30 * mib, MemLimit: 512 * mib,
		Pids: 19, ReadBps: 1 * kib, WriteBps: 4 * kib, RxBps: 15 * kib, TxBps: 60 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 472, Args: []string{"grafana", "server", "--homepath=/usr/share/grafana", "--config=/etc/grafana/grafana.ini", "--packaging=docker"}, CPU: 1, Mem: 1, IO: 1},
		},
		Env:           []string{"GF_PATHS_DATA=/var/lib/grafana", "GF_SECURITY_ADMIN_USER=admin", "GF_SECURITY_ADMIN_PASSWORD=hunter2"},
		Ports:         []fakedocker.Port{tcp(3000, "0.0.0.0", 3000)},
		Mounts:        []fakedocker.Mount{volume("monitoring_grafana-data", "/var/lib/grafana")},
		Nets:          []attachment{{"monitoring_default", "172.20.0.3"}},
		RestartPolicy: "always",
	},
	{
		Name: "monitoring-node-exporter-1", Image: "prom/node-exporter:v1.8.1",
		Project: "monitoring", Service: "node-exporter", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour, NetworkMode: "host",
		CPU: 0.01, CPUSwing: 0.005, SysShare: 0.5,
		Mem: 18 * mib, MemSwing: 1 * mib, MemFile: 2 * mib,
		Pids: 7, RxBps: 1.5 * mib, TxBps: 2.5 * mib,
		Procs: []procSpec{
			{NSpid: 1, UID: 65534, Args: []string{"/bin/node_exporter", "--path.procfs=/host/proc", "--path.sysfs=/host/sys", "--path.rootfs=/rootfs"}, CPU: 1, Mem: 1, IO: 1},
		},
		Mounts: []fakedocker.Mount{
			bind("/", "/rootfs", false),
			bind("/var/run/docker.sock", "/var/run/docker.sock", false),
		},
		RestartPolicy: "always",
	},
	{
		Name: "batch-job-1", Image: "shop-worker:latest", Project: "batch", Service: "job", Index: "1",
		State: "exited", ExitCode: 1, Up: 6 * time.Hour,
		Cmd:           []string{"python", "batch.py", "--once"},
		Env:           []string{"PYTHONUNBUFFERED=1", "BATCH_API_TOKEN=tok-77aa01"},
		Nets:          []attachment{{"batch_default", "172.21.0.2"}},
		RestartPolicy: "no",
	},
	{
		Name: "registry", Image: "registry:2",
		State: "running", Up: 12*24*time.Hour + 3*time.Hour, Cgroupfs: true,
		CPU: 0.001, SysShare: 0.3,
		Mem: 12 * mib, MemFile: 1 * mib,
		Pids: 8, RxBps: 100, TxBps: 100,
		Procs: []procSpec{
			{NSpid: 1, UID: 0, Args: []string{"registry", "serve", "/etc/docker/registry/config.yml"}, CPU: 1, Mem: 1, IO: 1},
		},
		Env:           []string{"REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY=/var/lib/registry", "REGISTRY_HTTP_SECRET=c0ffee42"},
		Ports:         []fakedocker.Port{tcp(5000, "0.0.0.0", 5000)},
		Mounts:        []fakedocker.Mount{volume("registry-data", "/var/lib/registry")},
		Nets:          []attachment{{"bridge", "172.17.0.2"}},
		RestartPolicy: "always",
	},
	{
		Name: "scratchpad", Image: "alpine:3.20",
		State: "running", Health: "unhealthy", Up: 37 * time.Minute, RestartCount: 4, Cgroupfs: true,
		CPU: 0.08, CPUSwing: 0.06, SysShare: 0.2,
		Mem: 64 * mib, MemSwing: 8 * mib, MemFile: 20 * mib,
		Pids: 2, ReadBps: 10 * kib, WriteBps: 5 * kib, RxBps: 2 * kib, TxBps: 1 * kib,
		Procs: []procSpec{
			{NSpid: 1, UID: 0, Args: []string{"sh", "-c", "while true; do sleep 1; done"}, CPU: 0.9, Mem: 0.7, IO: 1, Threads: 1},
			{NSpid: 21, UID: 0, Args: []string{"sleep", "1"}, CPU: 0.1, Mem: 0.3, Threads: 1},
		},
		HealthFlips:   true,
		TTY:           true,
		Nets:          []attachment{{"bridge", "172.17.0.3"}},
		RestartPolicy: "unless-stopped",
	},
}
