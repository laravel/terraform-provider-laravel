package provider

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const filesystemKeysAddr = "laravel_cloud_environment.staging"

func filesystemKeysConfig(baseURL, keys string) string {
	return clusterApplicationConfig(baseURL, "", keys)
}

// attachKeys changes the attached bucket keys of the test's environment, as
// the dashboard would.
func attachKeys(f *fakeCloud, keys ...client.FilesystemKeyAttachment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bucketKeys == nil {
		f.bucketKeys = map[string][]client.FilesystemKeyAttachment{}
	}
	for id, env := range f.envs {
		if env.Attributes.Name == "staging" {
			f.bucketKeys[id] = keys
		}
	}
}

func keysAttached(f *fakeCloud, want ...client.FilesystemKeyAttachment) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for id, env := range f.envs {
			if env.Attributes.Name == "staging" && !slices.Equal(f.bucketKeys[id], want) {
				return fmt.Errorf("attached bucket keys = %v, want %v", f.bucketKeys[id], want)
			}
		}
		return nil
	}
}

// TestEnvironmentFilesystemKeysDriftPlan: attachments changed outside
// Terraform show in the next plan, and the apply puts the configured ones
// back.
func TestEnvironmentFilesystemKeysDriftPlan(t *testing.T) {
	uploads := client.FilesystemKeyAttachment{ID: "key-2", Disk: "uploads", IsDefaultDisk: true}
	backups := client.FilesystemKeyAttachment{ID: "key-1", Disk: "backups"}
	// Not in the order the API lists them.
	const keys = `
  filesystem_keys = [
    { key_id = "key-2", disk = "uploads", is_default_disk = true },
    { key_id = "key-1", disk = "backups" },
  ]`

	for name, outside := range map[string][]client.FilesystemKeyAttachment{
		"detached":        {backups},
		"all detached":    {},
		"attached":        {uploads, backups, {ID: "key-3", Disk: "extra"}},
		"disk renamed":    {{ID: "key-2", Disk: "files", IsDefaultDisk: true}, backups},
		"default changed": {{ID: "key-2", Disk: "uploads"}, {ID: "key-1", Disk: "backups", IsDefaultDisk: true}},
	} {
		t.Run(name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := filesystemKeysConfig(baseURL, keys)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config, Check: keysAttached(f, uploads, backups)},
					{Config: config, ConfigPlanChecks: planNothing()},
					{
						PreConfig: func() { attachKeys(f, outside...) },
						Config:    config,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(filesystemKeysAddr, plancheck.ResourceActionUpdate),
						}},
						Check: keysAttached(f, uploads, backups),
					},
					{Config: config, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// TestEnvironmentFilesystemKeysUnmanagedPlan: left unset, attachments made in
// the dashboard are neither recorded nor detached, after an import either. An
// empty list does manage them.
func TestEnvironmentFilesystemKeysUnmanagedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	media := client.FilesystemKeyAttachment{ID: "key-1", Disk: "media", IsDefaultDisk: true}
	unset := filesystemKeysConfig(baseURL, "")
	unmanaged := []statecheck.StateCheck{
		statecheck.ExpectKnownValue(filesystemKeysAddr, tfjsonpath.New("filesystem_keys"), knownvalue.Null()),
	}
	empty := filesystemKeysConfig(baseURL, "  filesystem_keys = []")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: unset},
			{
				PreConfig:         func() { attachKeys(f, media) },
				Config:            unset,
				ConfigPlanChecks:  planNothing(),
				ConfigStateChecks: unmanaged,
			},
			{
				// Imported, it is null as in the state above.
				Config:                  unset,
				ResourceName:            filesystemKeysAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"php_version"},
			},
			{
				Config:           unset,
				ConfigPlanChecks: planNothing(),
				Check:            keysAttached(f, media),
			},
			{Config: empty, Check: keysAttached(f)},
			{
				PreConfig: func() { attachKeys(f, media) },
				Config:    empty,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(filesystemKeysAddr, plancheck.ResourceActionUpdate),
				}},
				Check: keysAttached(f),
			},
			{Config: empty, ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentFilesystemKeysSharedKeyPlan: the API lists a key once even
// when it is attached under two disks, which must not read as a detach. One
// disk that is neither of them is a change.
func TestEnvironmentFilesystemKeysSharedKeyPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := filesystemKeysConfig(baseURL, `
  filesystem_keys = [
    { key_id = "key-1", disk = "public", is_default_disk = true },
    { key_id = "key-1", disk = "private" },
  ]`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{Config: config, ConfigPlanChecks: planNothing()},
			{
				PreConfig: func() {
					attachKeys(f, client.FilesystemKeyAttachment{ID: "key-1", Disk: "unexpected", IsDefaultDisk: true})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(filesystemKeysAddr, plancheck.ResourceActionUpdate),
				}},
				Check: keysAttached(f,
					client.FilesystemKeyAttachment{ID: "key-1", Disk: "public", IsDefaultDisk: true},
					client.FilesystemKeyAttachment{ID: "key-1", Disk: "private"}),
			},
		},
	})
}

func TestReadFilesystemKeys(t *testing.T) {
	model := func(id, disk string, isDefault bool) FilesystemKeyModel {
		return FilesystemKeyModel{KeyID: types.StringValue(id), Disk: types.StringValue(disk), IsDefaultDisk: types.BoolValue(isDefault)}
	}
	reported := func(keys ...FilesystemKeyModel) *client.BucketKeys {
		out := &client.BucketKeys{Data: []client.BucketKeyIdentifier{}}
		for _, k := range keys {
			id := client.BucketKeyIdentifier{ID: k.KeyID.ValueString()}
			id.Meta.Disk, id.Meta.IsDefaultDisk = k.Disk.ValueString(), k.IsDefaultDisk.ValueBool()
			out.Data = append(out.Data, id)
		}
		return out
	}
	a, b, c := model("key-a", "a", true), model("key-b", "b", false), model("key-c", "c", false)
	a2, a3 := model("key-a", "a2", false), model("key-a", "a3", false)

	for name, tc := range map[string]struct {
		recorded []FilesystemKeyModel
		attached *client.BucketKeys
		want     []FilesystemKeyModel
	}{
		"not included":            {[]FilesystemKeyModel{a}, nil, []FilesystemKeyModel{a}},
		"included without a list": {[]FilesystemKeyModel{a}, &client.BucketKeys{}, []FilesystemKeyModel{a}},
		"unset":                   {nil, reported(a), nil},
		"empty stays empty":       {[]FilesystemKeyModel{}, reported(), []FilesystemKeyModel{}},
		"all detached":            {[]FilesystemKeyModel{a, b}, reported(), []FilesystemKeyModel{}},
		"another order":           {[]FilesystemKeyModel{b, a}, reported(a, b), []FilesystemKeyModel{b, a}},
		"new ones follow":         {[]FilesystemKeyModel{b}, reported(c, a, b), []FilesystemKeyModel{b, c, a}},
		"changed keeps its place": {[]FilesystemKeyModel{b, a}, reported(a2, b), []FilesystemKeyModel{b, a2}},
		"key under two disks":     {[]FilesystemKeyModel{a, a2, b}, reported(a, b), []FilesystemKeyModel{a, a2, b}},
		"second of two disks":     {[]FilesystemKeyModel{a, a2, b}, reported(a2, b), []FilesystemKeyModel{a, a2, b}},
		"neither of two disks":    {[]FilesystemKeyModel{a, b, a2}, reported(a3, b), []FilesystemKeyModel{a3, b}},
		"both disks detached":     {[]FilesystemKeyModel{a, a2, b}, reported(b), []FilesystemKeyModel{b}},
	} {
		t.Run(name, func(t *testing.T) {
			got := slices.Clone(tc.recorded)
			readFilesystemKeys(&got, tc.attached)
			if !filesystemKeysEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
