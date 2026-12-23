// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package container

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

var findContainerIDBenchmarkSink FullID

func TestFindContainerIDExactRootTakesPrecedence(t *testing.T) {
	rootDir := t.TempDir()
	target := "sandbox"
	for _, id := range []FullID{
		{SandboxID: target, ContainerID: target},
		{SandboxID: target + "-extra", ContainerID: target + "-extra"},
	} {
		if err := os.WriteFile(buildPath(rootDir, id, stateFileExtension), nil, 0600); err != nil {
			t.Fatalf("creating state file for %+v: %v", id, err)
		}
	}

	want := FullID{SandboxID: target, ContainerID: target}
	for _, rootOnly := range []bool{false, true} {
		got, err := findContainerID(rootDir, target, rootOnly)
		if err != nil {
			t.Fatalf("findContainerID(%q, rootOnly=%t): %v", target, rootOnly, err)
		}
		if got != want {
			t.Errorf("findContainerID(%q, rootOnly=%t): got %+v, want %+v", target, rootOnly, got, want)
		}
	}
}

func TestFindContainerIDAmbiguousRootAndSubcontainerSameID(t *testing.T) {
	rootDir := t.TempDir()
	rootID := FullID{SandboxID: "dup", ContainerID: "dup"}
	subID := FullID{SandboxID: "other", ContainerID: "dup"}
	for _, id := range []FullID{rootID, subID} {
		if err := os.WriteFile(buildPath(rootDir, id, stateFileExtension), nil, 0600); err != nil {
			t.Fatalf("creating state file for %+v: %v", id, err)
		}
	}

	if _, err := findContainerID(rootDir, "dup", false); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("findContainerID(%q, rootOnly=false): got err=%v, want ambiguous error", "dup", err)
	}
	got, err := findContainerID(rootDir, "dup", true)
	if err != nil {
		t.Fatalf("findContainerID(%q, rootOnly=true): %v", "dup", err)
	}
	if got != rootID {
		t.Errorf("findContainerID(%q, rootOnly=true): got %+v, want %+v", "dup", got, rootID)
	}
}

func TestFindContainerIDLongSubcontainerID(t *testing.T) {
	rootDir := t.TempDir()
	// A 128-character subcontainer ID fits in `<cid>_sandbox:<sid>.state` under
	// a short sandbox ID, while probing `<cid>_sandbox:<cid>.state` exceeds
	// Linux's 255-byte NAME_MAX and returns ENAMETOOLONG.
	longID := strings.Repeat("a", 128)
	want := FullID{SandboxID: "sb", ContainerID: longID}
	if err := os.WriteFile(buildPath(rootDir, want, stateFileExtension), nil, 0600); err != nil {
		t.Fatalf("creating state file: %v", err)
	}

	for _, rootOnly := range []bool{false, true} {
		got, err := findContainerID(rootDir, longID, rootOnly)
		if err != nil {
			t.Fatalf("findContainerID(len=%d, rootOnly=%t): %v", len(longID), rootOnly, err)
		}
		if got != want {
			t.Errorf("findContainerID(len=%d, rootOnly=%t): got %+v, want %+v", len(longID), rootOnly, got, want)
		}
	}
}

func TestFindContainerIDExactSubcontainerTakesPrecedence(t *testing.T) {
	rootDir := t.TempDir()
	for _, id := range []FullID{
		{SandboxID: "sb", ContainerID: "sub"},
		{SandboxID: "sb", ContainerID: "sub-extra"},
	} {
		if err := os.WriteFile(buildPath(rootDir, id, stateFileExtension), nil, 0600); err != nil {
			t.Fatalf("creating state file for %+v: %v", id, err)
		}
	}

	got, err := findContainerID(rootDir, "sub", false)
	if err != nil {
		t.Fatalf("findContainerID(%q): %v", "sub", err)
	}
	want := FullID{SandboxID: "sb", ContainerID: "sub"}
	if got != want {
		t.Errorf("findContainerID(%q): got %+v, want %+v", "sub", got, want)
	}
}

func TestFindContainerIDSubcontainerFallback(t *testing.T) {
	rootDir := t.TempDir()
	want := FullID{SandboxID: "sandbox", ContainerID: "container"}
	if err := os.WriteFile(buildPath(rootDir, want, stateFileExtension), nil, 0600); err != nil {
		t.Fatalf("creating state file: %v", err)
	}

	got, err := findContainerID(rootDir, want.ContainerID, false)
	if err != nil {
		t.Fatalf("findContainerID(%q): %v", want.ContainerID, err)
	}
	if got != want {
		t.Errorf("findContainerID(%q): got %+v, want %+v", want.ContainerID, got, want)
	}
}

func TestFindContainerIDAmbiguousPrefix(t *testing.T) {
	rootDir := t.TempDir()
	for _, id := range []FullID{
		{SandboxID: "sandbox-1", ContainerID: "sandbox-1"},
		{SandboxID: "sandbox-2", ContainerID: "sandbox-2"},
	} {
		if err := os.WriteFile(buildPath(rootDir, id, stateFileExtension), nil, 0600); err != nil {
			t.Fatalf("creating state file for %+v: %v", id, err)
		}
	}

	for _, rootOnly := range []bool{false, true} {
		_, err := findContainerID(rootDir, "sandbox", rootOnly)
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("findContainerID(%q, rootOnly=%t): got err=%v, want ambiguous error", "sandbox", rootOnly, err)
		}
	}
}

func TestFindContainerIDNotFoundAndInvalid(t *testing.T) {
	rootDir := t.TempDir()
	for _, id := range []FullID{
		{SandboxID: "sandbox-1", ContainerID: "sandbox-1"},
		{SandboxID: "sandbox-2", ContainerID: "sandbox-2"},
	} {
		if err := os.WriteFile(buildPath(rootDir, id, stateFileExtension), nil, 0600); err != nil {
			t.Fatalf("creating state file for %+v: %v", id, err)
		}
	}

	for _, rootOnly := range []bool{false, true} {
		if _, err := findContainerID(rootDir, "missing", rootOnly); !os.IsNotExist(err) {
			t.Errorf("findContainerID(%q, rootOnly=%t): got err=%v, want os.ErrNotExist", "missing", rootOnly, err)
		}
		if _, err := findContainerID(rootDir, "../invalid", rootOnly); !os.IsNotExist(err) {
			t.Errorf("findContainerID(%q, rootOnly=%t): got err=%v, want os.ErrNotExist", "../invalid", rootOnly, err)
		}
		if _, err := findContainerID(rootDir, "", rootOnly); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Errorf("findContainerID(%q, rootOnly=%t): got err=%v, want ambiguous error", "", rootOnly, err)
		}
	}
}

// If LockForNew gets the lock on a deleted lock file, it must retry on the
// current one, to exclude processes that open the lock file later.
func TestLockForNewAfterDestroy(t *testing.T) {
	for _, tc := range []struct {
		name string
		// recreate is true if another process creates a new lock file before the
		// lock on the deleted file is released.
		recreate bool
	}{
		{name: "deleted"},
		{name: "recreated", recreate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			id := FullID{SandboxID: "sandbox", ContainerID: "container"}
			owner := StateFile{RootDir: rootDir, ID: id}
			if err := owner.lock(); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(owner.lockPath())
			if err != nil {
				t.Fatal(err)
			}

			waiter := StateFile{RootDir: rootDir, ID: id}
			locked := make(chan error, 1)
			go func() { locked <- waiter.LockForNew() }()
			waitForBlockedFlock(t, info.Sys().(*syscall.Stat_t).Ino)

			if err := owner.Destroy(); err != nil {
				t.Fatalf("Destroy() failed: %v", err)
			}
			if tc.recreate {
				if err := os.WriteFile(owner.lockPath(), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			owner.UnlockOrDie()
			if err := <-locked; err != nil {
				t.Fatalf("LockForNew() failed: %v", err)
			}
			defer waiter.UnlockOrDie()

			late := flock.New(waiter.lockPath())
			defer late.Close()
			if ok, err := late.TryLock(); err != nil {
				t.Fatalf("TryLock() failed: %v", err)
			} else if ok {
				t.Error("two processes hold the lock for the same container ID")
			}
		})
	}
}

// waitForBlockedFlock waits until a process waits for a lock on the file with
// the given inode number.
func waitForBlockedFlock(t *testing.T, ino uint64) {
	t.Helper()
	// Example of a line for a blocked lock, where 456 is the inode number:
	// "1: -> FLOCK  ADVISORY  WRITE 123 08:01:456 0 EOF".
	inode := fmt.Sprintf(":%d ", ino)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		locks, err := os.ReadFile("/proc/locks")
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(locks), "\n") {
			if strings.Contains(line, "-> FLOCK") && strings.Contains(line, inode) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no process is waiting for the lock, /proc/locks:\n%s", locks)
		}
	}
}

func BenchmarkFindExactRootContainerIDAtSandboxDensity(b *testing.B) {
	for _, density := range []int{1, 1000, 4000, 7000} {
		b.Run(fmt.Sprintf("sandboxes-%d", density), func(b *testing.B) {
			rootDir := b.TempDir()
			for i := 0; i < density; i++ {
				id := FullID{
					SandboxID:   fmt.Sprintf("sandbox-%08d", i),
					ContainerID: fmt.Sprintf("sandbox-%08d", i),
				}
				for _, extension := range []string{stateFileExtension, "lock"} {
					if err := os.WriteFile(buildPath(rootDir, id, extension), nil, 0600); err != nil {
						b.Fatalf("creating %s file %d: %v", extension, i, err)
					}
				}
			}

			target := fmt.Sprintf("sandbox-%08d", density/2)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				got, err := findContainerID(rootDir, target, true)
				if err != nil {
					b.Fatal(err)
				}
				findContainerIDBenchmarkSink = got
			}
		})
	}
}
