package proxmox

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"os/exec"
	"strings"
	"testing"
)

func TestInstallerAddressIsOnlyReservedForManagedIPv4(t *testing.T) {
	p := &ProxmoxProvider{internalIPPrefix: "10.250.0", internalGateway: "10.250.0.1"}
	ip, gw, ok := p.installerNAT(101, "nat_ipv4")
	if !ok || ip != "10.250.0.3" || gw != "10.250.0.1" {
		t.Fatal(ip, gw, ok)
	}
	for _, network := range []string{"dedicated_ipv4", "ipv6_only", "nat_ipv4_ipv6", "no_port_mapping"} {
		if _, _, ok := p.installerNAT(101, network); ok {
			t.Fatal(network)
		}
	}
	for _, g := range []string{"10.250.0.0", "10.250.0.3", "10.250.1.1", "10.250.0.255", "abc"} {
		p.internalGateway = g
		if _, _, ok := p.installerNAT(101, "nat_ipv4"); ok {
			t.Fatal(g)
		}
	}
}

func TestPieEthernetNetworkMedia(t *testing.T) {
	// Android 9 IpConfigStore version 3 with a /24 link, default route,
	// two DNS servers, proxy NONE and string interface ID (not the v2 int).
	want, err := hex.DecodeString("00000003" +
		"000c697041737369676e6d656e740006535441544943" +
		"000b6c696e6b41646472657373000a31302e3235302e302e3300000018" +
		"0007676174657761790000000000000001000a31302e3235302e302e31" +
		"0003646e730007382e382e382e380003646e730007382e382e342e34" +
		"000d70726f787953657474696e677300044e4f4e45000269640004657468300003656f73")
	got := pieEthernetConfig("10.250.0.3", "10.250.0.1")
	if err != nil || string(got) != string(want) || len(got) > 256 {
		t.Fatalf("%x %v", got, err)
	}
	cmd := pieNetworkMediaCommand(101, "10.250.0.3", "10.250.0.1")
	for _, part := range []string{base64.StdEncoding.EncodeToString(want), "ocvnet.bin", "OCV_NET", "ocv-net-101-", "qm set 101 --ide0"} {
		if !strings.Contains(cmd, part) {
			t.Fatalf("missing %q", part)
		}
	}
	if strings.Contains(cmd, "Autounattend") || strings.Contains(cmd, "--ide2") {
		t.Fatal(cmd)
	}
	if out, e := exec.Command("sh", "-n", "-c", cmd).CombinedOutput(); e != nil {
		t.Fatalf("%s %v", out, e)
	}
}

func TestInstallerWindowsNetworkOnly(t *testing.T) {
	const stock = "https://download.testip.xyz/windows/en-us_windows_11_business_editions_version_25h2_updated_may_2026_x64_dvd_b0a33d61.iso"
	if !supportsWindowsNetworkMedia(stock + "?token=foo") {
		t.Fatal(stock)
	}
	for _, other := range []string{strings.Replace(stock, "/windows/", "/windows-virtio/", 1), strings.Replace(stock, "11_", "7_", 1), strings.Replace(stock, "x64", "arm64", 1), strings.Replace(stock, "testip.xyz", "example.org", 1), "https://download.testip.xyz/windows/custom.iso?url=" + stock} {
		if supportsWindowsNetworkMedia(other) {
			t.Fatal(other)
		}
	}
	if installerNIC("net0: e1000=01:00:00:00:00:01,bridge=x") != "" || installerNIC("net1: e1000=02:00:00:00:00:02") != "" {
		t.Fatal("invalid NIC accepted")
	}
	mac := installerNIC("name: demo\nnet0: e1000=BC:24:11:ac:0a:04,bridge=vmbr1\n")
	if mac != "BC-24-11-AC-0A-04" {
		t.Fatal(mac)
	}
	answer := windowsNetworkAnswer(mac, "10.250.0.3", "10.250.0.1")
	var parsed struct {
		Settings []struct {
			Pass       string `xml:"pass,attr"`
			Components []struct {
				Name string `xml:"name,attr"`
			} `xml:"component"`
		} `xml:"settings"`
	}
	if err := xml.Unmarshal([]byte(answer), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Settings) != 1 || parsed.Settings[0].Pass != "specialize" || len(parsed.Settings[0].Components) != 2 || parsed.Settings[0].Components[0].Name != "Microsoft-Windows-TCPIP" || parsed.Settings[0].Components[1].Name != "Microsoft-Windows-DNS-Client" || strings.Count(answer, mac) != 2 || !strings.Contains(answer, "10.250.0.3/24") || !strings.Contains(answer, "10.250.0.1") {
		t.Fatal(answer)
	}
	for _, key := range []string{"AcceptEula", "Password", "DiskConfiguration", "UserAccounts", "RunSynchronous", "ImageInstall"} {
		if strings.Contains(answer, key) {
			t.Fatal(key)
		}
	}
	if removeUnusedNetworkMedia("101;echo") != "" {
		t.Fatal("invalid VM id")
	}
	for _, cmd := range []string{windowsNetworkMediaCommand(101, answer), removeUnusedNetworkMedia("101")} {
		if !strings.Contains(cmd, "ocv-net-101-") || !strings.Contains(cmd, "${hash%% *}") {
			t.Fatal(cmd)
		}
		if out, e := exec.Command("sh", "-n", "-c", cmd).CombinedOutput(); e != nil {
			t.Fatalf("%s %v", out, e)
		}
	}
}
