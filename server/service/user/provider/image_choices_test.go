package provider

import (
	"testing"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/model/system"
	"oneclickvirt/model/user"

	"go.uber.org/zap"
)

func TestImageChoiceUserCatalogMatchesFilteredNode(t *testing.T) {
	db := finalizedSSHPortDB(t)
	if err := db.AutoMigrate(&providerModel.Provider{}, &system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	prev, log := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() { global.SetDB(prev); global.APP_LOG = log })
	node := providerModel.Provider{Name: "pve", Type: "pve", Architecture: "amd64", VirtualMachineEnabled: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	base := system.SystemImage{Name: "Debian 12", URL: "https://github.com/oneclickvirt/pve_kvm_images/releases/download/debian/debian12.qcow2", OSType: "debian", ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", Status: "active", GuestBootTimeoutSeconds: 600}
	rows := []system.SystemImage{base, base, base, base, base}
	rows[0].StatusManuallySet = true
	rows[1].ProviderType = "pve"
	rows[0].Architecture = "x86_64"
	rows[0].DescriptionZh = "自动部署"
	rows[0].DescriptionEn = "Automatic deployment"
	rows[2].Architecture = "arm64"
	rows[3].InstanceType = "container"
	rows[4].ProviderType = "kubevirt"
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	service := NewService()
	check := func(data []user.SystemImageResponse, err error) {
		t.Helper()
		if err != nil || len(data) != 1 {
			t.Fatalf("choices: %+v, %v", data, err)
		}
		got := data[0]
		if got.ID != rows[0].ID || got.DescriptionZh != "自动部署" || got.DescriptionEn != "Automatic deployment" || got.SetupMode != "unattended" || got.GuestBootTimeoutSeconds != 600 {
			t.Fatalf("incorrect metadata: %+v", got)
		}
	}
	check(service.GetSystemImages(1, user.SystemImagesRequest{ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OsType: "debian"}))
	check(service.GetFilteredSystemImages(1, node.ID, "vm"))
}
