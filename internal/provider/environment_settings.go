package provider

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// This file maps the environment settings that sit outside the original
// attribute set: serving, start command, build add-ons, hibernation wake-ups,
// Nightwatch, bucket attachments, response headers and firewall toggles.
//
// Readable settings follow the same rules as the rest of the resource: Read
// overwrites them from the API, and a setting the configuration leaves unset
// takes whatever the platform reports, so upgrading the provider adopts values
// set in the dashboard instead of planning to reset them. nightwatch_token is
// never reported back, so it keeps its configured value, and filesystem_keys is
// followed only once it is configured, like the other attachments.

// isSet reports whether a planned value was configured, as opposed to null or
// still unknown because an Optional+Computed attribute was left unset.
func isSet(v interface {
	IsNull() bool
	IsUnknown() bool
}) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func servingModeFromAPI(env *client.EnvironmentData) types.String {
	if env.Attributes.Serving == nil || env.Attributes.Serving.Mode == "" {
		return types.StringNull()
	}
	return types.StringValue(env.Attributes.Serving.Mode)
}

func servingRootFromAPI(env *client.EnvironmentData) types.String {
	if env.Attributes.Serving == nil {
		return types.StringNull()
	}
	return types.StringPointerValue(env.Attributes.Serving.Root)
}

// wakeUpIntervalFromAPI maps the API's interval onto the attribute. Null means
// periodic wake-ups are off, which the configuration spells 0, so a prior 0 is
// kept rather than turned into null and reported as a change.
func wakeUpIntervalFromAPI(api *int64, prior types.Int64) types.Int64 {
	if api == nil {
		if isSet(prior) && prior.ValueInt64() == 0 {
			return prior
		}
		return types.Int64Null()
	}
	return types.Int64Value(*api)
}

func hstsFromAPI(env *client.EnvironmentData) (maxAge types.Int64, includeSubdomains, preload types.Bool) {
	h := env.Attributes.NetworkSettings.ResponseHeaders.HSTS
	if h == nil {
		return types.Int64Null(), types.BoolNull(), types.BoolNull()
	}
	return types.Int64PointerValue(h.MaxAge), types.BoolValue(h.IncludeSubdomains), types.BoolValue(h.Preload)
}

// buildAddonsFromAPI maps the reported add-ons onto the attribute: null when
// the API does not report them, and an empty set when there are none.
func buildAddonsFromAPI(api *[]string) types.Set {
	if api == nil {
		return types.SetNull(types.StringType)
	}
	slugs := make([]attr.Value, 0, len(*api))
	for _, slug := range *api {
		slugs = append(slugs, types.StringValue(slug))
	}
	return types.SetValueMust(types.StringType, slugs)
}

// buildAddonsRequest renders the add-ons for the PATCH body, each with its
// version if it has one configured. An empty set becomes an empty list, which
// removes every add-on.
func buildAddonsRequest(v types.Set, versions types.Map) *[]client.BuildAddon {
	configured := versions.Elements()
	addons := make([]client.BuildAddon, 0, len(v.Elements()))
	for _, e := range v.Elements() {
		if slug, ok := e.(types.String); ok {
			version, _ := configured[slug.ValueString()].(types.String)
			addons = append(addons, client.BuildAddon{Slug: slug.ValueString(), Version: version.ValueString()})
		}
	}
	return &addons
}

// buildAddonVersionsFromAPI maps the reported versions onto the attribute, for
// the add-ons that prior has a version for. Like the attachments, a version is
// followed only once it is configured, so leaving one out never plans to
// remove it. Null when the API does not report them.
func buildAddonVersionsFromAPI(api map[string]string, prior types.Map) types.Map {
	if api == nil || !isSet(prior) {
		return types.MapNull(types.StringType)
	}
	versions := make(map[string]attr.Value, len(prior.Elements()))
	for slug := range prior.Elements() {
		if version, ok := api[slug]; ok {
			versions[slug] = types.StringValue(version)
		}
	}
	return types.MapValueMust(types.StringType, versions)
}

// buildAddonVersionsDiffer reports whether plan sets a version that current
// does not have. One that plan leaves out needs no update, since the add-on
// keeps the version it has.
func buildAddonVersionsDiffer(plan, current types.Map) bool {
	have := current.Elements()
	for slug, version := range plan.Elements() {
		if !version.Equal(have[slug]) {
			return true
		}
	}
	return false
}

// validateBuildAddonVersions refuses a version for an add-on that build_addons
// does not install, and an empty one, which would be sent as no version.
func validateBuildAddonVersions(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) {
	var addons types.Set
	var versions types.Map
	diags.Append(config.GetAttribute(ctx, path.Root("build_addons"), &addons)...)
	diags.Append(config.GetAttribute(ctx, path.Root("build_addon_versions"), &versions)...)

	for slug, version := range versions.Elements() {
		at := path.Root("build_addon_versions").AtMapKey(slug)
		if v, ok := version.(types.String); ok && !v.IsUnknown() && v.ValueString() == "" {
			diags.AddAttributeError(at, "Missing build add-on version",
				fmt.Sprintf("build_addon_versions has no version for %q. Set one, or remove the entry to keep the "+
					"version the add-on has.", slug))
		}
		if lacksBuildAddon(addons, slug) {
			diags.AddAttributeError(at, "Version of a build add-on that is not installed",
				fmt.Sprintf("build_addon_versions sets a version for %q, which is not in build_addons. Add it there, "+
					"or remove its version.", slug))
		}
	}
}

// lacksBuildAddon reports whether slug is certainly not one of the add-ons. One
// that is still unknown may turn out to be it.
func lacksBuildAddon(addons types.Set, slug string) bool {
	return !addons.IsUnknown() && !slices.ContainsFunc(addons.Elements(), func(e attr.Value) bool {
		return e.IsUnknown() || e.Equal(types.StringValue(slug))
	})
}

// refuseVersionOfMissingBuildAddon refuses a plan that changes the version of
// an add-on the environment will not have. The configuration was checked for
// that already, so it happens only with build_addons in ignore_changes, which
// puts the add-ons the environment has in the plan. The version would never be
// sent, and every plan would offer it again.
func refuseVersionOfMissingBuildAddon(ctx context.Context, req resource.ModifyPlanRequest, diags *diag.Diagnostics) {
	var addons types.Set
	var planned, current types.Map
	diags.Append(req.Plan.GetAttribute(ctx, path.Root("build_addons"), &addons)...)
	diags.Append(req.Plan.GetAttribute(ctx, path.Root("build_addon_versions"), &planned)...)
	diags.Append(req.State.GetAttribute(ctx, path.Root("build_addon_versions"), &current)...)

	have := current.Elements()
	for slug, version := range planned.Elements() {
		// A version that does not change needs no update, as when
		// ignore_changes carries over the one of an add-on being removed.
		if !version.Equal(have[slug]) && lacksBuildAddon(addons, slug) {
			diags.AddAttributeError(path.Root("build_addon_versions").AtMapKey(slug),
				"Version of a build add-on that is not installed",
				fmt.Sprintf("build_addon_versions sets a version for %q, which the environment does not have. Terraform "+
					"does not install it either, most likely because build_addons is listed in lifecycle.ignore_changes. "+
					"Install the add-on in Laravel Cloud, remove its version, or remove build_addons from ignore_changes.", slug))
		}
	}
}

// setsBuildAddonVersion reports whether an update sets the version of an add-on.
func setsBuildAddonVersion(req *client.UpdateEnvironmentRequest) bool {
	return req.BuildAddons != nil && slices.ContainsFunc(*req.BuildAddons, func(a client.BuildAddon) bool { return a.Version != "" })
}

// mapSettingsToState copies the readable settings from an API response.
func mapSettingsToState(env *client.EnvironmentData, state *EnvironmentResourceModel) {
	a := env.Attributes
	state.ServingMode = servingModeFromAPI(env)
	state.ServingRoot = servingRootFromAPI(env)
	state.StartCommand = types.StringPointerValue(a.StartCommand)
	state.HibernationWakeUpInterval = wakeUpIntervalFromAPI(a.HibernationWakeUpInterval, state.HibernationWakeUpInterval)
	if a.BuildAddons != nil {
		state.BuildAddons = buildAddonsFromAPI(a.BuildAddons)
	}
	if a.BuildAddonVersions != nil {
		state.BuildAddonVersions = buildAddonVersionsFromAPI(a.BuildAddonVersions, state.BuildAddonVersions)
	}
	// The published response schema leaves some of these out (robots_tag and
	// browser_integrity_check among them). A setting the response does not
	// carry keeps its prior value: reading its absence as null would plan to
	// send it again on every apply.
	rh := a.NetworkSettings.ResponseHeaders
	keepStringIfAbsent(&state.ResponseHeadersFrame, rh.Frame)
	keepStringIfAbsent(&state.ResponseHeadersContentType, rh.ContentType)
	keepStringIfAbsent(&state.ResponseHeadersRobotsTag, rh.RobotsTag)
	if rh.HSTS != nil {
		state.ResponseHeadersHSTSMaxAge, state.ResponseHeadersHSTSIncludeSubdomains, state.ResponseHeadersHSTSPreload = hstsFromAPI(env)
	}
	keepBoolIfAbsent(&state.FirewallBlockPath, a.NetworkSettings.Firewall.BlockPath)
	keepBoolIfAbsent(&state.FirewallBrowserIntegrityCheck, a.NetworkSettings.Firewall.BrowserIntegrityCheck)
}

func keepStringIfAbsent(dst *types.String, api *string) {
	if api != nil {
		*dst = types.StringValue(*api)
	}
}

func keepInt64IfAbsent(dst *types.Int64, api *int64) {
	if api != nil {
		*dst = types.Int64Value(*api)
	}
}

func keepBoolIfAbsent(dst *types.Bool, api *bool) {
	if api != nil {
		*dst = types.BoolValue(*api)
	}
}

// setUnknownSettingsFromAPI resolves the readable settings the configuration
// left unset to what a freshly created (or adopted) environment reports.
func setUnknownSettingsFromAPI(plan *EnvironmentResourceModel, env *client.EnvironmentData) {
	var api EnvironmentResourceModel
	mapSettingsToState(env, &api)
	if plan.BuildAddons.IsUnknown() {
		plan.BuildAddons = buildAddonsFromAPI(env.Attributes.BuildAddons)
	}
	for _, f := range []struct{ plan, api *types.String }{
		{&plan.ServingMode, &api.ServingMode},
		{&plan.ServingRoot, &api.ServingRoot},
		{&plan.StartCommand, &api.StartCommand},
		{&plan.ResponseHeadersFrame, &api.ResponseHeadersFrame},
		{&plan.ResponseHeadersContentType, &api.ResponseHeadersContentType},
		{&plan.ResponseHeadersRobotsTag, &api.ResponseHeadersRobotsTag},
	} {
		if f.plan.IsUnknown() {
			*f.plan = *f.api
		}
	}
	for _, f := range []struct{ plan, api *types.Int64 }{
		{&plan.HibernationWakeUpInterval, &api.HibernationWakeUpInterval},
		{&plan.ResponseHeadersHSTSMaxAge, &api.ResponseHeadersHSTSMaxAge},
	} {
		if f.plan.IsUnknown() {
			*f.plan = *f.api
		}
	}
	for _, f := range []struct{ plan, api *types.Bool }{
		{&plan.ResponseHeadersHSTSIncludeSubdomains, &api.ResponseHeadersHSTSIncludeSubdomains},
		{&plan.ResponseHeadersHSTSPreload, &api.ResponseHeadersHSTSPreload},
		{&plan.FirewallBlockPath, &api.FirewallBlockPath},
		{&plan.FirewallBrowserIntegrityCheck, &api.FirewallBrowserIntegrityCheck},
	} {
		if f.plan.IsUnknown() {
			*f.plan = *f.api
		}
	}
}

// wakeUpIntervalRequest renders the interval for the PATCH body: 0 (or null)
// turns periodic wake-ups off, which the API spells null.
func wakeUpIntervalRequest(v types.Int64) *client.NullableInt {
	if v.IsNull() || v.ValueInt64() == 0 {
		return &client.NullableInt{Null: true}
	}
	return &client.NullableInt{Value: int(v.ValueInt64())}
}

func nullableStringRequest(v types.String) *client.NullableString {
	return &client.NullableString{Value: v.ValueString(), Null: v.IsNull()}
}

// filesystemKeysRequest renders the bucket attachments. A nil list (the
// attribute removed) becomes an empty one, which detaches every bucket.
func filesystemKeysRequest(keys []FilesystemKeyModel) *[]client.FilesystemKeyAttachment {
	out := make([]client.FilesystemKeyAttachment, 0, len(keys))
	for _, k := range keys {
		out = append(out, client.FilesystemKeyAttachment{
			ID:            k.KeyID.ValueString(),
			Disk:          k.Disk.ValueString(),
			IsDefaultDisk: k.IsDefaultDisk.ValueBool(),
		})
	}
	return &out
}

// readFilesystemKeys records the bucket keys the API reports for attachments
// the configuration manages. The API lists them in no defined order, so
// recorded ones keep their place, with what changed about them, and new ones
// follow. Keys left unset stay unset: attachments made in the dashboard are
// not managed, and recording them would plan to detach them.
func readFilesystemKeys(dst *[]FilesystemKeyModel, attached *client.BucketKeys) {
	if *dst == nil || !attached.Reported() {
		return
	}
	reportedKeys := map[string]FilesystemKeyModel{}
	var order []string
	for _, k := range attached.Data {
		order = append(order, k.ID)
		reportedKeys[k.ID] = FilesystemKeyModel{
			KeyID:         types.StringValue(k.ID),
			Disk:          types.StringValue(k.Meta.Disk),
			IsDefaultDisk: types.BoolValue(k.Meta.IsDefaultDisk),
		}
	}
	recorded := map[string]bool{}

	keys := make([]FilesystemKeyModel, 0, len(order))
	for _, k := range *dst {
		id := k.KeyID.ValueString()
		reported, ok := reportedKeys[id]
		if !ok {
			continue
		}
		// The API lists a key once. For one attached under several disks, a
		// report that matches one of them says nothing about the others; one
		// that matches none means they changed.
		if slices.Contains(*dst, reported) {
			keys = append(keys, k)
		} else if !recorded[id] {
			keys = append(keys, reported)
		}
		recorded[id] = true
	}
	for _, id := range order {
		if !recorded[id] {
			keys = append(keys, reportedKeys[id])
		}
	}
	*dst = keys
}

func filesystemKeysEqual(a, b []FilesystemKeyModel) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].KeyID.Equal(b[i].KeyID) || !a[i].Disk.Equal(b[i].Disk) || !a[i].IsDefaultDisk.Equal(b[i].IsDefaultDisk) {
			return false
		}
	}
	return true
}

// hstsRequest renders the HSTS setting. The API takes its three fields only
// together, so all three are always sent.
func hstsRequest(maxAge types.Int64, includeSubdomains, preload types.Bool) *client.HSTSRequest {
	h := &client.HSTSRequest{
		IncludeSubdomains: includeSubdomains.ValueBool(),
		Preload:           preload.ValueBool(),
	}
	if maxAge.IsNull() || maxAge.IsUnknown() {
		h.MaxAge = client.NullableInt{Null: true}
	} else {
		h.MaxAge = client.NullableInt{Value: int(maxAge.ValueInt64())}
	}
	return h
}

// servingRequest renders a change of served directory. The mode cannot change
// after creation and must be sent as the current one.
func servingRequest(mode string, root types.String) *client.ServingRequest {
	if mode == "" {
		mode = "process"
	}
	return &client.ServingRequest{Mode: mode, Root: *nullableStringRequest(root)}
}

// addSettingsFromStateDiff adds every changed setting to an update request and
// reports whether it added any.
func addSettingsFromStateDiff(req *client.UpdateEnvironmentRequest, plan, state EnvironmentResourceModel) bool {
	changed := false
	if !plan.ServingRoot.Equal(state.ServingRoot) {
		req.Serving = servingRequest(state.ServingMode.ValueString(), plan.ServingRoot)
		changed = true
	}
	if !plan.StartCommand.Equal(state.StartCommand) {
		req.StartCommand = nullableStringRequest(plan.StartCommand)
		changed = true
	}
	if isSet(plan.BuildAddons) && (!plan.BuildAddons.Equal(state.BuildAddons) ||
		buildAddonVersionsDiffer(plan.BuildAddonVersions, state.BuildAddonVersions)) {
		req.BuildAddons = buildAddonsRequest(plan.BuildAddons, plan.BuildAddonVersions)
		changed = true
	}
	if !plan.HibernationWakeUpInterval.Equal(state.HibernationWakeUpInterval) {
		req.HibernationWakeUpInterval = wakeUpIntervalRequest(plan.HibernationWakeUpInterval)
		changed = true
	}
	if !plan.NightwatchToken.Equal(state.NightwatchToken) {
		req.NightwatchToken = nullableStringRequest(plan.NightwatchToken)
		changed = true
	}
	// Removed from the configuration, null removes the role.
	if !plan.AwsRoleArn.Equal(state.AwsRoleArn) {
		req.AwsRoleArn = nullableStringRequest(plan.AwsRoleArn)
		changed = true
	}
	if !filesystemKeysEqual(plan.FilesystemKeys, state.FilesystemKeys) {
		req.FilesystemKeys = filesystemKeysRequest(plan.FilesystemKeys)
		changed = true
	}
	for _, f := range []struct {
		plan, state types.String
		dst         **string
	}{
		{plan.ResponseHeadersFrame, state.ResponseHeadersFrame, &req.ResponseHeadersFrame},
		{plan.ResponseHeadersContentType, state.ResponseHeadersContentType, &req.ResponseHeadersContentType},
		{plan.ResponseHeadersRobotsTag, state.ResponseHeadersRobotsTag, &req.ResponseHeadersRobotsTag},
	} {
		if isSet(f.plan) && !f.plan.Equal(f.state) {
			*f.dst = f.plan.ValueStringPointer()
			changed = true
		}
	}
	if !plan.ResponseHeadersHSTSMaxAge.Equal(state.ResponseHeadersHSTSMaxAge) ||
		!plan.ResponseHeadersHSTSIncludeSubdomains.Equal(state.ResponseHeadersHSTSIncludeSubdomains) ||
		!plan.ResponseHeadersHSTSPreload.Equal(state.ResponseHeadersHSTSPreload) {
		req.ResponseHeadersHSTS = hstsRequest(plan.ResponseHeadersHSTSMaxAge, plan.ResponseHeadersHSTSIncludeSubdomains, plan.ResponseHeadersHSTSPreload)
		changed = true
	}
	for _, f := range []struct {
		plan, state types.Bool
		dst         **bool
	}{
		{plan.FirewallBlockPath, state.FirewallBlockPath, &req.FirewallBlockPath},
		{plan.FirewallBrowserIntegrityCheck, state.FirewallBrowserIntegrityCheck, &req.FirewallBrowserIntegrityCheck},
	} {
		if isSet(f.plan) && !f.plan.Equal(f.state) {
			*f.dst = f.plan.ValueBoolPointer()
			changed = true
		}
	}
	return changed
}

// addSettingsFromCreateDiff adds every configured setting that differs from a
// freshly created (or adopted) environment to the follow-up update request.
// plan is the plan as configured, before unknowns were resolved, so an
// Optional+Computed setting the user left unset is unknown and not sent.
func addSettingsFromCreateDiff(req *client.UpdateEnvironmentRequest, plan EnvironmentResourceModel, env *client.EnvironmentData) bool {
	var api EnvironmentResourceModel
	mapSettingsToState(env, &api)
	changed := false

	if isSet(plan.ServingRoot) && !plan.ServingRoot.Equal(api.ServingRoot) {
		req.Serving = servingRequest(api.ServingMode.ValueString(), plan.ServingRoot)
		changed = true
	}
	if isSet(plan.StartCommand) && !plan.StartCommand.Equal(api.StartCommand) {
		req.StartCommand = nullableStringRequest(plan.StartCommand)
		changed = true
	}
	if isSet(plan.BuildAddons) && (!plan.BuildAddons.Equal(buildAddonsFromAPI(env.Attributes.BuildAddons)) ||
		buildAddonVersionsDiffer(plan.BuildAddonVersions,
			buildAddonVersionsFromAPI(env.Attributes.BuildAddonVersions, plan.BuildAddonVersions))) {
		req.BuildAddons = buildAddonsRequest(plan.BuildAddons, plan.BuildAddonVersions)
		changed = true
	}
	if isSet(plan.HibernationWakeUpInterval) && !plan.HibernationWakeUpInterval.Equal(wakeUpIntervalFromAPI(env.Attributes.HibernationWakeUpInterval, plan.HibernationWakeUpInterval)) {
		req.HibernationWakeUpInterval = wakeUpIntervalRequest(plan.HibernationWakeUpInterval)
		changed = true
	}
	// Never reported, so sent whenever configured.
	if isSet(plan.NightwatchToken) {
		req.NightwatchToken = nullableStringRequest(plan.NightwatchToken)
		changed = true
	}
	// Not in the responses this works from.
	if plan.FilesystemKeys != nil {
		req.FilesystemKeys = filesystemKeysRequest(plan.FilesystemKeys)
		changed = true
	}
	// Environment create does not take the role, so it follows here, unless an
	// adopted environment already has it.
	if r := env.Attributes.AwsRoleArn; isSet(plan.AwsRoleArn) && (!r.Reported || !plan.AwsRoleArn.Equal(types.StringPointerValue(r.Value))) {
		req.AwsRoleArn = nullableStringRequest(plan.AwsRoleArn)
		changed = true
	}
	for _, f := range []struct {
		plan, api types.String
		dst       **string
	}{
		{plan.ResponseHeadersFrame, api.ResponseHeadersFrame, &req.ResponseHeadersFrame},
		{plan.ResponseHeadersContentType, api.ResponseHeadersContentType, &req.ResponseHeadersContentType},
		{plan.ResponseHeadersRobotsTag, api.ResponseHeadersRobotsTag, &req.ResponseHeadersRobotsTag},
	} {
		if isSet(f.plan) && !f.plan.Equal(f.api) {
			*f.dst = f.plan.ValueStringPointer()
			changed = true
		}
	}
	// HSTS goes out as a whole, so a field left unset keeps the reported value.
	if isSet(plan.ResponseHeadersHSTSMaxAge) || isSet(plan.ResponseHeadersHSTSIncludeSubdomains) || isSet(plan.ResponseHeadersHSTSPreload) {
		maxAge, sub, pre := api.ResponseHeadersHSTSMaxAge, api.ResponseHeadersHSTSIncludeSubdomains, api.ResponseHeadersHSTSPreload
		if isSet(plan.ResponseHeadersHSTSMaxAge) {
			maxAge = plan.ResponseHeadersHSTSMaxAge
		}
		if isSet(plan.ResponseHeadersHSTSIncludeSubdomains) {
			sub = plan.ResponseHeadersHSTSIncludeSubdomains
		}
		if isSet(plan.ResponseHeadersHSTSPreload) {
			pre = plan.ResponseHeadersHSTSPreload
		}
		if !maxAge.Equal(api.ResponseHeadersHSTSMaxAge) || !sub.Equal(api.ResponseHeadersHSTSIncludeSubdomains) || !pre.Equal(api.ResponseHeadersHSTSPreload) {
			req.ResponseHeadersHSTS = hstsRequest(maxAge, sub, pre)
			changed = true
		}
	}
	for _, f := range []struct {
		plan, api types.Bool
		dst       **bool
	}{
		{plan.FirewallBlockPath, api.FirewallBlockPath, &req.FirewallBlockPath},
		{plan.FirewallBrowserIntegrityCheck, api.FirewallBrowserIntegrityCheck, &req.FirewallBrowserIntegrityCheck},
	} {
		if isSet(f.plan) && !f.plan.Equal(f.api) {
			*f.dst = f.plan.ValueBoolPointer()
			changed = true
		}
	}
	return changed
}
