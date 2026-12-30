package proxmox

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"oneclickvirt/global"
	"oneclickvirt/utils"
)

// ipconfig0 records the address reserved on the managed NAT bridge. It is
// readable by the port mapper before the guest has a network or guest agent.
// An installer without cloud-init still needs in-guest network configuration.
func (p *ProxmoxProvider) installerNAT(vmid int, networkType string) (ip, gateway string, ok bool) {
	if networkType != "nat_ipv4" {
		return "", "", false
	}
	addr, err := netip.ParseAddr(p.vmidToInternalIP(vmid))
	gw, gwErr := netip.ParseAddr(p.getInternalGateway())
	if err != nil || gwErr != nil || !addr.Is4() || !addr.IsPrivate() || addr == gw ||
		!netip.PrefixFrom(addr, 24).Contains(gw) || gw.As4()[3] == 0 || gw.As4()[3] == 255 {
		return "", "", false
	}
	return addr.String(), gw.String(), true
}

// Limit the answer file to the stock x64 catalog. In particular never
// override an answer file on custom, repacked or driver-integrated media.
func supportsWindowsNetworkMedia(image string) bool {
	u, err := url.Parse(image)
	if err != nil || u.Scheme != "https" || u.Host != "download.testip.xyz" || u.User != nil || path.Dir(u.Path) != "/windows" {
		return false
	}
	name := path.Base(u.Path)
	if !strings.Contains(name, "_x64_dvd_") || !strings.HasSuffix(name, ".iso") {
		return false
	}
	for _, family := range []string{"10", "11", "server_2016", "server_2019", "server_2022", "server_2025"} {
		if strings.Contains(name, "_windows_"+family+"_") {
			return true
		}
	}
	return false
}

func installerNIC(config string) string {
	for _, line := range strings.Split(config, "\n") {
		value, found := strings.CutPrefix(strings.TrimSpace(line), "net0:")
		if !found {
			continue
		}
		first, _, _ := strings.Cut(value, ",")
		_, raw, ok := strings.Cut(first, "=")
		mac, err := net.ParseMAC(raw)
		if ok && err == nil && len(mac) == 6 && mac[0]&1 == 0 && mac.String() != "00:00:00:00:00:00" {
			return strings.ToUpper(strings.ReplaceAll(mac.String(), ":", "-"))
		}
	}
	return ""
}

// Restrict unattended processing to TCP/IP and DNS in specialize. Do not
// supply Windows Setup with disk, edition, license or account directives.
func windowsNetworkAnswer(mac, ip, gateway string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">
  <settings pass="specialize">
    <component name="Microsoft-Windows-TCPIP" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <Interfaces><Interface wcm:action="add">
        <Ipv4Settings><DhcpEnabled>false</DhcpEnabled></Ipv4Settings>
        <Identifier>%[1]s</Identifier>
        <UnicastIpAddresses><IpAddress wcm:action="add" wcm:keyValue="1">%[2]s/24</IpAddress></UnicastIpAddresses>
        <Routes><Route wcm:action="add"><Identifier>0</Identifier><Prefix>0.0.0.0/0</Prefix><NextHopAddress>%[3]s</NextHopAddress></Route></Routes>
      </Interface></Interfaces>
    </component>
    <component name="Microsoft-Windows-DNS-Client" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <Interfaces><Interface wcm:action="add">
        <Identifier>%[1]s</Identifier>
        <DNSServerSearchOrder>
          <IpAddress wcm:action="add" wcm:keyValue="1">8.8.8.8</IpAddress>
          <IpAddress wcm:action="add" wcm:keyValue="2">8.8.4.4</IpAddress>
        </DNSServerSearchOrder>
      </Interface></Interfaces>
    </component>
  </settings>
</unattend>`, mac, ip, gateway)
}

const installerISOFolder = "/var/lib/vz/template/iso"

func windowsNetworkMediaCommand(vmid int, answer string) string {
	return installerNetworkMediaCommand(vmid, "printf '%s\\n' "+shellSingleQuote(answer)+" > \"$work/data/Autounattend.xml\"")
}

// Android 9 EthernetConfigStore reads IpConfigStore v3, with big-endian
// integers and Java writeUTF strings. These keys and IPv4 literals are ASCII.
func pieEthernetConfig(ip, gateway string) []byte {
	var buf bytes.Buffer
	number := func(n uint32) { buf.Write(binary.BigEndian.AppendUint32(nil, n)) }
	field := func(s string) {
		buf.Write(binary.BigEndian.AppendUint16(nil, uint16(len(s))))
		buf.WriteString(s)
	}
	number(3)
	field("ipAssignment")
	field("STATIC")
	field("linkAddress")
	field(ip)
	number(24)
	field("gateway")
	number(0)
	number(1)
	field(gateway)
	for _, dns := range []string{"8.8.8.8", "8.8.4.4"} {
		field("dns")
		field(dns)
	}
	field("proxySettings")
	field("NONE")
	field("id")
	field("eth0")
	field("eos")
	return buf.Bytes()
}

func pieNetworkMediaCommand(vmid int, ip, gateway string) string {
	config := base64.StdEncoding.EncodeToString(pieEthernetConfig(ip, gateway))
	return installerNetworkMediaCommand(vmid, "printf '%s' "+shellSingleQuote(config)+" | base64 -d > \"$work/data/ocvnet.bin\"")
}

// Build a separate non-bootable CD. Never put per-VM addresses in a shared
// installer. The hash gives cleanup an ownership check independent of VMID reuse.
func installerNetworkMediaCommand(vmid int, writeFile string) string {
	return fmt.Sprintf(`set -eu
cd %s
work=$(mktemp -d .ocv-net.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/data"
%s
if command -v genisoimage >/dev/null 2>&1; then set -- genisoimage
elif command -v xorriso >/dev/null 2>&1; then set -- xorriso -as mkisofs
else exit 127
fi
"$@" -quiet -J -V OCV_NET -o "$work/net.iso" "$work/data"
hash=$(sha256sum < "$work/net.iso")
file="ocv-net-%d-${hash%%%% *}.iso"
ln "$work/net.iso" "$file"
if ! qm set %d --ide0 "local:iso/$file,media=cdrom"; then
  if config=$(qm config %d) && ! printf '%%s\n' "$config" | grep -Fq "$file"; then rm -f -- "$file"; fi
  exit 1
fi`, shellSingleQuote(installerISOFolder), writeFile, vmid, vmid, vmid)
}

func (p *ProxmoxProvider) attachWindowsNetwork(ctx context.Context, vmid int, ip, gateway string) {
	config, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, fmt.Sprintf("qm config %d", vmid), 10*time.Second)
	mac := installerNIC(config)
	if err != nil || mac == "" || strings.Contains(config, "ide0:") {
		global.APP_LOG.Info("无法确认 Windows 网卡或空闲光驱，保留手动网络配置", zap.Int("vmid", vmid))
		return
	}
	cmd := windowsNetworkMediaCommand(vmid, windowsNetworkAnswer(mac, ip, gateway))
	if _, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, cmd, 30*time.Second); err != nil {
		global.APP_LOG.Warn("Windows 网络应答盘不可用，请在安装后手动设置静态地址", zap.Int("vmid", vmid), zap.Error(err))
	}
}

func removeUnusedNetworkMedia(vmid string) string {
	id, err := strconv.Atoi(vmid)
	if err != nil || id < MinVMID || id > MaxVMID {
		return ""
	}
	return fmt.Sprintf(`set -eu
cd %s
test -d /etc/pve/qemu-server
for file in ocv-net-%d-*.iso; do
  [ -f "$file" ] && [ ! -L "$file" ] || continue
  hash=$(sha256sum < "$file")
  [ "$file" = "ocv-net-%d-${hash%%%% *}.iso" ] || continue
  refs=0
  grep -rFq -- "local:iso/$file" /etc/pve/qemu-server/ || refs=$?
  [ "$refs" = 1 ] || continue
  rm -f -- "$file"
done`, shellSingleQuote(installerISOFolder), id, id)
}
