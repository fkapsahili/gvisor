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
	"os"
	"path/filepath"
	"strings"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"gvisor.dev/gvisor/runsc/boot/sentryapi"
	"gvisor.dev/gvisor/runsc/config"
	"gvisor.dev/gvisor/runsc/specutils"
)

func TestDestroyGoferMountConfMismatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		confs specutils.GoferMountConfFlags
	}{
		{name: "no configs", confs: specutils.GoferMountConfFlags{}},
		{name: "missing submount config", confs: specutils.GoferMountConfFlags{
			{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay},
		}},
		{name: "surplus config", confs: specutils.GoferMountConfFlags{
			{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay},
			{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay},
			{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			c := &Container{
				ID: "container",
				Spec: &specs.Spec{
					Root:   &specs.Root{Path: rootDir},
					Mounts: []specs.Mount{{Type: "bind", Source: t.TempDir(), Destination: "/mnt"}},
				},
				Status:          Stopped,
				Saver:           StateFile{RootDir: t.TempDir(), ID: FullID{SandboxID: "sandbox", ContainerID: "container"}},
				allowWrite:      true,
				GoferMountConfs: tc.confs,
			}
			filestore := sentryapi.SelfFilestorePath(rootDir, c.sandboxID())
			if err := os.WriteFile(filestore, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := c.Destroy(); err == nil || !strings.Contains(err.Error(), "gofer mount config count") {
				t.Errorf("Destroy() = %v, want a gofer mount config count error", err)
			}
			// Destroy does not remove filestores based on configs that do not
			// match the mounts.
			if _, err := os.Stat(filestore); err != nil {
				t.Errorf("Stat(%q) = %v, want the filestore to remain", filestore, err)
			}
		})
	}
}

func TestDestroySelfFilestore(t *testing.T) {
	for _, mount := range []string{"rootfs", "bind"} {
		for _, state := range []string{"present", "missing_file", "nonempty_directory"} {
			t.Run(mount+"/"+state, func(t *testing.T) {
				mountDir := t.TempDir()
				c := &Container{
					ID:         "container",
					Spec:       &specs.Spec{Root: &specs.Root{Path: mountDir}},
					Status:     Stopped,
					Saver:      StateFile{RootDir: t.TempDir(), ID: FullID{SandboxID: "sandbox", ContainerID: "container"}},
					allowWrite: true,
					GoferMountConfs: specutils.GoferMountConfFlags{
						{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay},
					},
				}
				if mount == "bind" {
					c.Spec.Root.Path = t.TempDir()
					c.Spec.Mounts = []specs.Mount{{Type: "bind", Source: mountDir, Destination: "/mnt"}}
					c.GoferMountConfs[0].Upper = specutils.NoOverlay
					c.GoferMountConfs = append(c.GoferMountConfs, specutils.GoferMountConf{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay})
				}
				filestore := sentryapi.SelfFilestorePath(mountDir, c.sandboxID())
				switch state {
				case "present":
					if err := os.WriteFile(filestore, nil, 0600); err != nil {
						t.Fatal(err)
					}
				case "nonempty_directory":
					// A nonempty directory makes removal fail even when run as root.
					if err := os.Mkdir(filestore, 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(filestore, "child"), nil, 0600); err != nil {
						t.Fatal(err)
					}
				}

				err := c.Destroy()
				if state == "nonempty_directory" {
					if err == nil || !strings.Contains(err.Error(), "failed to delete filestore file") {
						t.Fatalf("Destroy() = %v, want filestore removal error", err)
					}
				} else {
					if err != nil {
						t.Fatalf("Destroy() failed: %v", err)
					}
					if _, err := os.Stat(filestore); !os.IsNotExist(err) {
						t.Errorf("Stat(%q) = %v, want not exist", filestore, err)
					}
				}
			})
		}
	}
}

func TestCreateGoferFilestoresStale(t *testing.T) {
	const staleData = "stale"
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		// stale is true if all mount sources have a filestore already.
		stale bool
		// repeatMount is true if the bind mount source is mounted twice.
		repeatMount bool
		// shareMount is true if the bind mount is shared within the pod.
		shareMount bool
		wantErr    bool
	}{
		{
			name: "no leftovers",
		},
		{
			name:  "leftovers",
			stale: true,
		},
		{
			name:        "sandbox container with leftovers",
			annotations: map[string]string{specutils.ContainerdContainerTypeAnnotation: specutils.ContainerdContainerTypeSandbox},
			stale:       true,
		},
		{
			name:        "subcontainer with leftovers",
			annotations: map[string]string{specutils.ContainerdContainerTypeAnnotation: specutils.ContainerdContainerTypeContainer},
			stale:       true,
			wantErr:     true,
		},
		{
			name:       "shared mount with leftovers",
			stale:      true,
			shareMount: true,
		},
		{
			name:        "repeated mount",
			repeatMount: true,
			wantErr:     true,
		},
		{
			name:        "repeated mount with leftovers",
			stale:       true,
			repeatMount: true,
			wantErr:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDir, bindDir := t.TempDir(), t.TempDir()
			selfConf := specutils.GoferMountConf{Lower: specutils.Lisafs, Upper: specutils.SelfOverlay}
			c := &Container{
				Spec: &specs.Spec{
					Root:        &specs.Root{Path: rootDir},
					Mounts:      []specs.Mount{{Type: "bind", Source: bindDir, Destination: "/mnt"}},
					Annotations: tc.annotations,
				},
				Saver:           StateFile{ID: FullID{SandboxID: "sandbox", ContainerID: "container"}},
				GoferMountConfs: specutils.GoferMountConfFlags{selfConf, selfConf},
			}
			if tc.repeatMount {
				c.Spec.Mounts = append(c.Spec.Mounts, specs.Mount{Type: "bind", Source: bindDir, Destination: "/mnt2"})
				c.GoferMountConfs = append(c.GoferMountConfs, selfConf)
			}
			mountHints := &sentryapi.PodMountHints{}
			if tc.shareMount {
				var err error
				mountHints, err = sentryapi.NewPodMountHints(&specs.Spec{Annotations: map[string]string{
					sentryapi.MountPrefix + "vol.source": bindDir,
					sentryapi.MountPrefix + "vol.type":   "tmpfs",
					sentryapi.MountPrefix + "vol.share":  "pod",
				}})
				if err != nil {
					t.Fatalf("NewPodMountHints() failed: %v", err)
				}
				if hint := mountHints.FindMount(bindDir); hint == nil || !hint.ShouldShareMount() {
					t.Fatalf("mount %q is not shared", bindDir)
				}
			}
			// The test process stands in for the gofer. Both have the same root.
			c.GoferPid.Store(os.Getpid())
			filestores := []string{
				sentryapi.SelfFilestorePath(rootDir, c.sandboxID()),
				sentryapi.SelfFilestorePath(bindDir, c.sandboxID()),
			}
			if tc.stale {
				for _, filestore := range filestores {
					if err := os.WriteFile(filestore, []byte(staleData), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}

			mountConfs, err := specutils.MountConfs(c.Spec.Mounts, c.GoferMountConfs)
			if err != nil {
				t.Fatalf("MountConfs() failed: %v", err)
			}
			files, err := c.createGoferFilestores(config.Overlay2{}, mountHints, mountConfs)
			for _, f := range files {
				defer f.Close()
			}

			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "repeated submounts are not supported") {
					t.Errorf("createGoferFilestores() = %v, want a repeated submounts error", err)
				}
				if !specutils.IsRootContainer(c.Spec) {
					for _, filestore := range filestores {
						if data, err := os.ReadFile(filestore); err != nil || string(data) != staleData {
							t.Errorf("ReadFile(%q) = %q, %v, want %q", filestore, data, err, staleData)
						}
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("createGoferFilestores() failed: %v", err)
			}
			if len(files) != len(filestores) {
				t.Fatalf("createGoferFilestores() returned %d files, want %d", len(files), len(filestores))
			}
			for i, f := range files {
				got, err := f.Stat()
				if err != nil {
					t.Fatal(err)
				}
				if got.Size() != 0 {
					t.Errorf("filestore %q has size %d, want 0", filestores[i], got.Size())
				}
				want, err := os.Stat(filestores[i])
				if err != nil {
					t.Fatal(err)
				}
				if !os.SameFile(got, want) {
					t.Errorf("returned file %d is not the file at %q", i, filestores[i])
				}
			}
		})
	}
}

// An unshared mount must not reuse a filestore that already exists.
func TestCreateSelfFilestoreRejectsExisting(t *testing.T) {
	mountDir := t.TempDir()
	c := &Container{Saver: StateFile{ID: FullID{SandboxID: "sandbox", ContainerID: "container"}}}

	f, err := c.createGoferFilestoreInSelf("", mountDir, &sentryapi.PodMountHints{})
	if err != nil {
		t.Fatalf("first createGoferFilestoreInSelf() failed: %v", err)
	}
	defer f.Close()

	if f2, err := c.createGoferFilestoreInSelf("", mountDir, &sentryapi.PodMountHints{}); err == nil {
		f2.Close()
		t.Error("second createGoferFilestoreInSelf() succeeded, want an error because the filestore exists")
	}
}
