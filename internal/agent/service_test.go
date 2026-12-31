package agent

import (
	"reflect"
	"testing"
)

func TestBuildServiceArgsBrokerMode(t *testing.T) {
	cfg := Config{
		BrokerURL: "http://deskci-broker:5060",
		Token:     "secret-tok",
		Name:      "vm114-a1",
		Slots:     4,
		Tags:      []string{"windows", "dotnet10"},
		WorkDir:   `C:\deskci\a1\_work`,
	}
	got := BuildServiceArgs(cfg)
	want := []string{
		"agent", "run",
		"--broker", "http://deskci-broker:5060",
		"--token", "secret-tok",
		"--name", "vm114-a1",
		"--slots", "4",
		"--tags", "windows,dotnet10",
		"--work-dir", `C:\deskci\a1\_work`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected broker service args:\n got: %v\nwant: %v", got, want)
	}
}

func TestBuildServiceArgsRegularMode(t *testing.T) {
	cfg := Config{
		ServerURL: "http://vm114:5050",
		Name:      "vm314-local",
		Slots:     2,
		Tags:      []string{"vs2022"},
		WorkDir:   `C:\deskci\314\_work`,
	}
	got := BuildServiceArgs(cfg)
	want := []string{
		"agent", "run",
		"--server", "http://vm114:5050",
		"--name", "vm314-local",
		"--slots", "2",
		"--tags", "vs2022",
		"--work-dir", `C:\deskci\314\_work`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected regular service args:\n got: %v\nwant: %v", got, want)
	}
}

func TestPoolWorkerDistinctDeterministicIDs(t *testing.T) {
	a1 := NewPoolWorker(PoolConfig{Name: "vm114-a1", BrokerURL: "http://broker:5060"})
	a1Again := NewPoolWorker(PoolConfig{Name: "vm114-a1", BrokerURL: "http://broker:5060"})
	a2 := NewPoolWorker(PoolConfig{Name: "vm114-a2", BrokerURL: "http://broker:5060"})

	if a1.id != a1Again.id {
		t.Fatalf("expected deterministic ID for vm114-a1, got %s vs %s", a1.id, a1Again.id)
	}
	if a1.id == a2.id {
		t.Fatalf("expected distinct IDs for vm114-a1 and vm114-a2, both got %s", a1.id)
	}
}
