package common

// GuestProfile documents the server-generated guest requirements returned by
// provider capability APIs.
type GuestProfile struct {
	OSType                string   `json:"osType"`
	InstanceType          string   `json:"instanceType"`
	Variant               string   `json:"variant,omitempty"`
	GuestArchitectures    []string `json:"guestArchitectures"`
	NeedKVM               bool     `json:"needKvm"`
	NeedBinder            bool     `json:"needBinder"`
	NeedPrivileged        bool     `json:"needPrivileged"`
	NeedSeccompUnconfined bool     `json:"needSeccompUnconfined"`
	MinCPU                int      `json:"minCpu"`
	MinMemoryMB           int64    `json:"minMemoryMB"`
	MinDiskMB             int64    `json:"minDiskMB"`
	MinKernelVersion      string   `json:"minKernelVersion,omitempty"`
	RequiresKnownHost     bool     `json:"requiresKnownHost"`
	WebConsole            bool     `json:"webConsole"`
}

// HostCapabilities documents the optional Agent/remote-probe result. Missing
// fields mean that an older Agent or an unavailable probe left the value
// unknown.
type HostCapabilities struct {
	Architecture         string `json:"architecture,omitempty"`
	KernelVersion        string `json:"kernelVersion,omitempty"`
	KVMReadableWritable  bool   `json:"kvmReadableWritable,omitempty"`
	BinderLinux          bool   `json:"binderLinux,omitempty"`
	AshmemLinux          bool   `json:"ashmemLinux,omitempty"`
	PrivilegedContainers bool   `json:"privilegedContainers,omitempty"`
	SeccompUnconfined    bool   `json:"seccompUnconfined,omitempty"`
	AvailableDiskMB      int64  `json:"availableDiskMB,omitempty"`
	Source               string `json:"source,omitempty"`
	ObservedAt           string `json:"observedAt,omitempty"`
}

// ProviderCapabilitiesResponse is the documented public contract for
// provider capability endpoints. Runtime responses may include additional
// resource and traffic fields for backward compatibility.
type ProviderCapabilitiesResponse struct {
	ID               uint              `json:"id"`
	Name             string            `json:"name"`
	Type             string            `json:"type"`
	SupportedTypes   []string          `json:"supportedTypes"`
	ContainerEnabled bool              `json:"containerEnabled"`
	VMEnabled        bool              `json:"vmEnabled"`
	Architecture     string            `json:"architecture"`
	GuestProfiles    []GuestProfile    `json:"guestProfiles"`
	HostCapabilities *HostCapabilities `json:"hostCapabilities,omitempty"`
}
