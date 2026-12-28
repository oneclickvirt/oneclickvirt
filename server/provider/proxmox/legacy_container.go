package proxmox

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"oneclickvirt/provider"
	"oneclickvirt/utils"
)

var archivedPCTImage = regexp.MustCompile(`(?i)(?:^|/)(?:archlinux-base_20(?:1[6-9]|2[012])[^/]*|centos-7-default_[^/]*|debian-[678][.]0-standard_[^/]*|devuan-[34][.]0-standard_[^/]*|fedora-(?:2[4-9]|3[3-9])-default_[^/]*|gentoo-current-(?:default|openrc)_[^/]*|opensuse-(?:15[.][0-5]|42[.][23])-default_[^/]*|ubuntu-(?:12[.]04|14[.]04|16[.](?:04|10)|19[.]10)-standard_[^/]*)[.]tar[.](?:xz|gz|zst)(?:[?#].*)?$`)

func archivedPCTFamily(imageURL string) string {
	lower := strings.ToLower(strings.SplitN(strings.SplitN(imageURL, "?", 2)[0], "#", 2)[0])
	if !strings.Contains(lower, "/github.com/oneclickvirt/pve_lxc_images/") &&
		!strings.Contains(lower, "/github.com/oneclickvirt/lxc_amd64_images/") {
		return ""
	}
	name := lower[strings.LastIndex(lower, "/")+1:]
	if !archivedPCTImage.MatchString(name) {
		return ""
	}
	for _, family := range []string{"archlinux", "centos", "debian", "devuan", "fedora", "gentoo", "opensuse", "ubuntu"} {
		if strings.HasPrefix(name, family+"-") || strings.HasPrefix(name, family+"_") {
			return family
		}
	}
	return ""
}

// resolveContainerTemplate carries the selected catalogue URL through both
// create routes. A user who selects a specific release must get that file,
// instead of a newer same-distribution database row.
func (p *ProxmoxProvider) resolveContainerTemplate(ctx context.Context, config *provider.InstanceConfig) error {
	if strings.TrimSpace(config.ImageURL) != "" {
		return p.prepareImage(ctx, config.Image, config.InstanceType, config.ImageURL, config.UseCDN)
	}
	image := &provider.InstanceConfig{
		Image:                      config.Image,
		InstanceType:               config.InstanceType,
		ImageImportTimeoutSeconds:  config.ImageImportTimeoutSeconds,
		InstanceInitTimeoutSeconds: config.InstanceInitTimeoutSeconds,
		GuestBootTimeoutSeconds:    config.GuestBootTimeoutSeconds,
	}
	if err := p.queryAndSetSystemImage(ctx, image); err != nil {
		return err
	}
	config.ImageURL, config.UseCDN = image.ImageURL, image.UseCDN
	config.ImageImportTimeoutSeconds = image.ImageImportTimeoutSeconds
	config.InstanceInitTimeoutSeconds = image.InstanceInitTimeoutSeconds
	config.GuestBootTimeoutSeconds = image.GuestBootTimeoutSeconds
	if config.ImageURL == "" {
		return fmt.Errorf("系统镜像 URL 为空: %s", config.Image)
	}
	return p.prepareImage(ctx, config.Image, config.InstanceType, config.ImageURL, config.UseCDN)
}

func (p *ProxmoxProvider) configureArchivedContainerSSH(ctx context.Context, vmid int, family string) error {
	lines := []string{
		"set -eu",
		"mkdir -p /var/run/sshd",
		"if ! ssh-keygen -A 2>/dev/null; then",
		"  test -s /etc/ssh/ssh_host_rsa_key || ssh-keygen -q -t rsa -b 3072 -N '' -f /etc/ssh/ssh_host_rsa_key",
		"fi",
		"sed -i 's/^#?Port[ \t].*/Port 22/' /etc/ssh/sshd_config || :",
		"sed -i 's/^#?PermitRootLogin[ \t].*/PermitRootLogin yes/' /etc/ssh/sshd_config || :",
		"sed -i 's/^#?PasswordAuthentication[ \t].*/PasswordAuthentication yes/' /etc/ssh/sshd_config || :",
	}
	if family == "archlinux" || family == "fedora" || family == "gentoo" || family == "opensuse" {
		lines = append(lines, "if systemctl --version 2>/dev/null | grep -q '^systemd 23[5-9]'; then")
		lines = append(lines, "  mkdir -p /etc/systemd/system/systemd-networkd.service.d /etc/systemd/system/sshd.service.d")
		lines = append(lines, "  printf '[Service]\nKeyringMode=inherit\n' > /etc/systemd/system/systemd-networkd.service.d/hosted.conf")
		lines = append(lines, "  printf '[Service]\nKeyringMode=inherit\n' > /etc/systemd/system/sshd.service.d/hosted.conf")
		lines = append(lines, "  systemctl daemon-reload")
		lines = append(lines, "fi")
	}
	switch family {
	case "archlinux":
		lines = append(lines, "if command -v systemctl >/dev/null 2>&1; then systemctl enable --now systemd-networkd.service; systemctl enable --now sshd.service; else rc-update add net.eth0 default; rc-service net.eth0 start; rc-update add sshd default; rc-service sshd start; fi")
	case "fedora", "centos":
		lines = append(lines, "if command -v systemctl >/dev/null 2>&1; then systemctl enable sshd.service; systemctl restart sshd.service; elif command -v service >/dev/null 2>&1; then service sshd restart || service sshd start; else /etc/init.d/sshd restart || /etc/init.d/sshd start; fi")
	case "debian", "ubuntu":
		lines = append(lines, "if command -v initctl >/dev/null 2>&1 && [ -f /etc/init/ssh.conf ]; then initctl restart ssh || initctl start ssh; elif command -v systemctl >/dev/null 2>&1; then systemctl enable ssh.service || :; systemctl restart ssh.service; else /etc/init.d/ssh restart || /etc/init.d/ssh start; fi")
	case "devuan", "gentoo":
		lines = append(lines, "if command -v rc-update >/dev/null 2>&1; then rc-update add sshd default; rc-service sshd restart || rc-service sshd start; elif command -v systemctl >/dev/null 2>&1; then systemctl enable sshd.service; systemctl restart sshd.service; else /etc/init.d/sshd restart || /etc/init.d/sshd start; fi")
	case "opensuse":
		lines = append(lines, "if command -v systemctl >/dev/null 2>&1; then systemctl unmask sshd.service || :; systemctl enable sshd.service; systemctl restart sshd.service; else service sshd restart || service sshd start; fi")
	}
	script := "pct exec " + fmt.Sprint(vmid) + " -- sh -c " + shellSingleQuote(strings.Join(lines, "\n"))
	if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, script); err != nil {
		return fmt.Errorf("配置归档 %s 容器 SSH 失败: %w", family, err)
	}
	return nil
}
