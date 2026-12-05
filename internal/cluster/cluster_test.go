package cluster

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"deltaapp.net/server/internal/snowflake"
)

// fakeReg is an in-memory Registry with the same slot rules as the SQL one.
type fakeReg struct {
	mu    sync.Mutex
	slots map[int]Node
	lost  map[string]bool
}

func newFakeReg() *fakeReg { return &fakeReg{slots: map[int]Node{}, lost: map[string]bool{}} }

func (f *fakeReg) ClaimWorker(_ context.Context, n Node, _ time.Duration) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for w, o := range f.slots {
		if o.InstanceID == n.InstanceID {
			delete(f.slots, w)
		}
	}
	first, last := 0, snowflake.MaxWorker
	if n.Worker >= 0 {
		first, last = n.Worker, n.Worker
	}
	for w := first; w <= last; w++ {
		if _, taken := f.slots[w]; !taken {
			n.Worker = w
			f.slots[w] = n
			return w, nil
		}
	}
	return 0, ErrNoWorker
}

func (f *fakeReg) HeartbeatNode(_ context.Context, n Node) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lost[n.InstanceID] {
		delete(f.lost, n.InstanceID)
		return false, nil
	}
	return true, nil
}

func (f *fakeReg) ReleaseNode(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for w, o := range f.slots {
		if o.InstanceID == id {
			delete(f.slots, w)
		}
	}
	return nil
}

func (f *fakeReg) ClusterNodes(context.Context, time.Duration) ([]Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Node
	for _, n := range f.slots {
		out = append(out, n)
	}
	return out, nil
}

func newCluster(reg Registry, worker int) *Cluster {
	c := &Cluster{reg: reg, opts: Options{Worker: worker, Addr: "10.0.0.1:1"}, done: make(chan struct{})}
	c.self = Node{Worker: worker, InstanceID: NewInstanceID(), Addr: "10.0.0.1:1"}
	return c
}

func TestInstancesGetDistinctWorkers(t *testing.T) {
	reg := newFakeReg()
	seen := map[int]bool{}
	for i := 0; i < 32; i++ {
		c := newCluster(reg, -1)
		if err := c.claim(context.Background()); err != nil {
			t.Fatal(err)
		}
		if seen[c.Worker()] {
			t.Fatalf("worker %d given twice", c.Worker())
		}
		seen[c.Worker()] = true
	}
	if err := newCluster(reg, -1).claim(context.Background()); !errors.Is(err, ErrNoWorker) {
		t.Fatalf("33rd instance: want ErrNoWorker, got %v", err)
	}
}

func TestPinnedWorkerConflict(t *testing.T) {
	reg := newFakeReg()
	a, b := newCluster(reg, 5), newCluster(reg, 5)
	if err := a.claim(context.Background()); err != nil || a.Worker() != 5 {
		t.Fatalf("a: %v worker=%d", err, a.Worker())
	}
	if err := b.claim(context.Background()); !errors.Is(err, ErrNoWorker) {
		t.Fatalf("b should be refused, got %v", err)
	}
}

func TestClaimAppliesWorkerToSnowflake(t *testing.T) {
	reg := newFakeReg()
	reg.slots[0] = Node{InstanceID: "other"}
	c := newCluster(reg, -1)
	if err := c.claim(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := snowflake.Worker(); got != c.Worker() || got != 1 {
		t.Fatalf("snowflake worker %d, cluster worker %d, want 1", got, c.Worker())
	}
	if w := snowflake.WorkerOf(snowflake.New('m')); w != 1 {
		t.Fatalf("id carries worker %d", w)
	}
}

func TestLostSlotIsReclaimed(t *testing.T) {
	reg := newFakeReg()
	c := newCluster(reg, -1)
	if err := c.claim(context.Background()); err != nil {
		t.Fatal(err)
	}
	old := c.Worker()
	// the lease expired and another instance took the slot while we were frozen
	reg.mu.Lock()
	reg.slots[old] = Node{InstanceID: "usurper", Worker: old}
	reg.lost[c.InstanceID()] = true
	reg.mu.Unlock()
	c.beat(context.Background())
	if c.Worker() == old {
		t.Fatalf("still on lost slot %d", old)
	}
	if snowflake.Worker() != c.Worker() {
		t.Fatal("snowflake not moved to the new slot")
	}
}

func TestNodesMarkSelf(t *testing.T) {
	reg := newFakeReg()
	a, b := newCluster(reg, -1), newCluster(reg, -1)
	a.claim(context.Background())
	b.claim(context.Background())
	nodes, err := a.Nodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	selfs := 0
	for _, n := range nodes {
		if n.Self {
			selfs++
			if n.InstanceID != a.InstanceID() {
				t.Fatal("wrong node marked self")
			}
		}
	}
	if selfs != 1 || len(nodes) != 2 {
		t.Fatalf("selfs=%d nodes=%d", selfs, len(nodes))
	}
}

func TestPickIPPrefersPrivateV4(t *testing.T) {
	mk := func(s string) net.Addr { ip, n, _ := net.ParseCIDR(s); n.IP = ip; return n }
	got := pickIP([]net.Addr{mk("127.0.0.1/8"), mk("169.254.1.1/16"), mk("8.8.4.4/24"), mk("2001:db8::1/64"), mk("172.18.0.3/16")})
	if got.String() != "172.18.0.3" {
		t.Fatalf("got %v", got)
	}
	got = pickIP([]net.Addr{mk("8.8.4.4/24"), mk("2001:db8::1/64")})
	if got.String() != "8.8.4.4" {
		t.Fatalf("got %v", got)
	}
	if pickIP([]net.Addr{mk("127.0.0.1/8")}) != nil {
		t.Fatal("loopback must not be picked")
	}
}

func TestNormalizeAddr(t *testing.T) {
	for in, want := range map[string]string{
		" 10.0.0.5:7831 ":          "10.0.0.5:7831",
		"http://10.0.0.5:7831/":    "10.0.0.5:7831",
		"https://delta.local:443/": "delta.local:443",
	} {
		if got := NormalizeAddr(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestDetectAddrHasPort(t *testing.T) {
	a := DetectAddr("7831")
	if !strings.HasSuffix(a, ":7831") {
		t.Fatalf("got %q", a)
	}
}

func TestBusDecodeSkipsOwnFrames(t *testing.T) {
	b := NewBus(nil, "me", "ns")
	if _, ok := b.decode(`{"from":"me","rooms":["a"],"data":{}}`); ok {
		t.Fatal("own frame delivered twice")
	}
	if _, ok := b.decode(`{"from":"you","rooms":[],"data":{}}`); ok {
		t.Fatal("frame without rooms accepted")
	}
	if _, ok := b.decode(`garbage`); ok {
		t.Fatal("garbage accepted")
	}
	f, ok := b.decode(`{"from":"you","rooms":["a","b"],"data":{"x":1}}`)
	if !ok || len(f.Rooms) != 2 || string(f.Data) != `{"x":1}` {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestNamespaceDiffersPerDatabase(t *testing.T) {
	if Namespace("postgres://a/x") == Namespace("postgres://a/y") {
		t.Fatal("namespace must be stable and per database")
	}
}
