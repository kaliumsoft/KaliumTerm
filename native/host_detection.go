package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// hostOS is an operating system a host's icon can show.
type hostOS struct {
	ID, Label, Monogram, Color string
	// pattern finds the system in a login banner.
	pattern *regexp.Regexp
}

func osKind(id, label, monogram, color, pattern string) hostOS {
	return hostOS{ID: id, Label: label, Monogram: monogram, Color: color, pattern: regexp.MustCompile(`(?i)\b(?:` + pattern + `)\b`)}
}

// hostSystems are the systems banners are checked for, the more specific
// first: a Raspberry Pi OS or Proxmox banner also names Debian, and most
// name Linux.
var hostSystems = []hostOS{
	osKind("raspberry", "Raspberry Pi OS", "Pi", "#c51a4a", `raspbian|raspberry pi|raspberrypi`),
	osKind("proxmox", "Proxmox VE", "Px", "#e57000", `proxmox`),
	osKind("truenas", "TrueNAS", "TN", "#0095d5", `truenas`),
	osKind("kali", "Kali Linux", "Ka", "#367bf0", `kali`),
	osKind("mint", "Linux Mint", "Mi", "#69a836", `linux mint`),
	osKind("ubuntu", "Ubuntu", "Ub", "#e95420", `ubuntu`),
	osKind("debian", "Debian", "De", "#a80030", `debian`),
	osKind("fedora", "Fedora", "Fe", "#3c6eb4", `fedora`),
	osKind("rocky", "Rocky Linux", "Ro", "#10b981", `rocky linux`),
	osKind("alma", "AlmaLinux", "Al", "#0f4266", `almalinux`),
	osKind("centos", "CentOS", "Ce", "#932279", `centos`),
	osKind("rhel", "Red Hat", "RH", "#cc0000", `red hat|rhel`),
	osKind("amazon", "Amazon Linux", "Am", "#d97706", `amazon linux`),
	osKind("manjaro", "Manjaro", "Mj", "#35bf5c", `manjaro`),
	osKind("arch", "Arch Linux", "Ar", "#1793d1", `arch linux|archlinux|-arch\d+`),
	osKind("alpine", "Alpine Linux", "Ap", "#0d597f", `alpine`),
	osKind("suse", "openSUSE", "Su", "#73ba25", `opensuse|suse`),
	osKind("nixos", "NixOS", "Nx", "#5277c3", `nixos`),
	osKind("gentoo", "Gentoo", "Ge", "#54487a", `gentoo`),
	osKind("synology", "Synology DSM", "Sy", "#4b5563", `synology`),
	osKind("openwrt", "OpenWrt", "OW", "#00a3d1", `openwrt`),
	osKind("freebsd", "FreeBSD", "FB", "#ab2b28", `freebsd`),
	osKind("openbsd", "OpenBSD", "OB", "#b08900", `openbsd`),
	osKind("macos", "macOS", "Mc", "#6b7280", `darwin|macos|mac os x`),
	osKind("windows", "Windows", "Wi", "#0078d4", `microsoft windows`),
	osKind("linux", "Linux", "Lx", "#374151", `linux|gnu`),
}

func systemByID(id string) (hostOS, bool) {
	for _, system := range hostSystems {
		if system.ID == id {
			return system, true
		}
	}
	return hostOS{}, false
}

// bannerLimit is how much of a session's first output is its banner.
const bannerLimit = 4 << 10

// detectHostOS names the system a login banner shows, or "".
func detectHostOS(banner []byte) string {
	banner = banner[:min(len(banner), bannerLimit)]
	for _, system := range hostSystems {
		if system.pattern.Match(banner) {
			return system.ID
		}
	}
	return ""
}

// hostOSRecord is a host's system: detected from its banner, or chosen,
// which detection then leaves alone.
type hostOSRecord struct {
	OS     string `json:"os"`
	Chosen bool   `json:"chosen,omitempty"`
}

// The systems are kept beside the saved data, in a file of their own, so
// that the saved data's format stays as earlier versions read it.
const hostOSFile = "host-os.json"

var hostOSMu sync.Mutex

func (w *workspace) hostOSPath() string {
	if w.store == nil {
		return ""
	}
	return filepath.Join(w.store.Dir(), hostOSFile)
}

// hostSystemsSaved returns the hosts' systems.
func (w *workspace) hostSystemsSaved() map[string]hostOSRecord {
	hostOSMu.Lock()
	defer hostOSMu.Unlock()
	return w.readHostOS()
}

func (w *workspace) readHostOS() map[string]hostOSRecord {
	systems := map[string]hostOSRecord{}
	path := w.hostOSPath()
	if path == "" {
		return systems
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 1<<20 {
		return systems
	}
	if json.Unmarshal(raw, &systems) != nil || systems == nil {
		return map[string]hostOSRecord{} // malformed or `null`: start empty
	}
	return systems
}

// setHostOS saves a host's system. A detected one does not replace one the
// user chose; choosing "" goes back to detection.
func (w *workspace) setHostOS(hostID, system string, chosen bool) (map[string]hostOSRecord, error) {
	if w.hostOSPath() == "" {
		return nil, errors.New(i18n.T("saved profiles are unavailable"))
	}
	if _, ok := w.store.Host(hostID); !ok {
		return nil, errors.New(i18n.T("saved host not found"))
	}
	if _, ok := systemByID(system); system != "" && !ok {
		return nil, fmt.Errorf(i18n.T("unknown system %q"), system)
	}
	hostOSMu.Lock()
	defer hostOSMu.Unlock()
	systems := w.readHostOS()
	current := systems[hostID]
	switch {
	case chosen && system == "":
		delete(systems, hostID)
	case chosen:
		systems[hostID] = hostOSRecord{OS: system, Chosen: true}
	case current.Chosen || system == "" || current.OS == system:
		return systems, nil
	default:
		systems[hostID] = hostOSRecord{OS: system}
	}
	// Forget the hosts that were deleted.
	for id := range systems {
		if _, ok := w.store.Host(id); !ok {
			delete(systems, id)
		}
	}
	raw, err := json.MarshalIndent(systems, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := storage.ReplacePrivateFile(w.hostOSPath(), append(raw, '\n')); err != nil {
		return nil, err
	}
	return systems, nil
}

// banner returns the start of a session's output, while the session
// still has it.
func (s *session) banner() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offset > 0 {
		return nil
	}
	return bytes.Clone(s.output[:min(len(s.output), bannerLimit)])
}
