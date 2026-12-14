package provider

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// The worker attribute sets the options of the one worker Laravel Cloud runs
// for a managed queue. The API creates that worker with the queue and refuses
// to create another, so it is configured through the instance rather than
// through laravel_cloud_background_process.

// maxWorkerOption is the largest value the API accepts for a numeric worker
// option.
const maxWorkerOption = 2592000

var queueWorkerAttrTypes = map[string]attr.Type{
	"tries":   types.Int64Type,
	"backoff": types.Int64Type,
	"timeout": types.Int64Type,
	"force":   types.BoolType,
}

func instanceQueueWorkerSchema() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional: true,
		Description: "Options of the managed queue's worker, the process Laravel Cloud runs for the queue, such as " +
			"queue:work for Laravel. Only for managed_queue instances. Which options a worker uses depends on the " +
			"framework: Laravel uses all four, Rails uses tries and backoff, Python uses timeout, and Laravel Go, Laravel Rust and Symfony use " +
			"none, because their applications configure retries and timeouts. Laravel Cloud rejects a new value for an option the " +
			"framework's worker does not use, except force = false, which it always accepts. An option left out uses the " +
			"worker's default. When unset, Terraform " +
			"leaves the worker's options alone; removing the attribute once set resets every option to its default. " +
			"Changes take effect when the environment is next deployed.",
		Attributes: map[string]schema.Attribute{
			"tries": schema.Int64Attribute{
				Optional:    true,
				Description: fmt.Sprintf("How many times a job is attempted before it fails (1-%d).", maxWorkerOption),
				Validators:  []validator.Int64{int64validator.Between(1, maxWorkerOption)},
			},
			"backoff": schema.Int64Attribute{
				Optional:    true,
				Description: fmt.Sprintf("Seconds to wait before retrying a job that failed (0-%d).", maxWorkerOption),
				Validators:  []validator.Int64{int64validator.Between(0, maxWorkerOption)},
			},
			"timeout": schema.Int64Attribute{
				Optional:    true,
				Description: fmt.Sprintf("Seconds a job may run before the worker stops it (0-%d).", maxWorkerOption),
				Validators:  []validator.Int64{int64validator.Between(0, maxWorkerOption)},
			},
			"force": schema.BoolAttribute{
				Optional:    true,
				Description: "Whether the worker keeps processing jobs while the application is in maintenance mode.",
			},
		},
	}
}

// queueWorkerOptions returns the options set on the attribute, keyed as the
// API's worker config. Null and unknown options are left out.
func queueWorkerOptions(o types.Object) map[string]any {
	opts := map[string]any{}
	if o.IsNull() || o.IsUnknown() {
		return opts
	}
	for k, v := range o.Attributes() {
		switch v := v.(type) {
		case types.Int64:
			if isSet(v) {
				opts[k] = v.ValueInt64()
			}
		case types.Bool:
			if isSet(v) {
				opts[k] = v.ValueBool()
			}
		}
	}
	return opts
}

// queueWorkerFromConfig reads the attribute from a worker's config, as
// decodeWorkerConfig returns it. An option the config does not hold is null.
// Options set from the Laravel Cloud dashboard come back as strings, such as
// "120" or "1", so those are read as the number or boolean they hold.
func queueWorkerFromConfig(cfg map[string]any) types.Object {
	num := func(k string) types.Int64 {
		switch v := cfg[k].(type) {
		case float64:
			if v == math.Trunc(v) {
				return types.Int64Value(int64(v))
			}
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return types.Int64Value(n)
			}
		}
		return types.Int64Null()
	}
	force := types.BoolNull()
	switch v := cfg["force"].(type) {
	case bool:
		force = types.BoolValue(v)
	case float64:
		if v == 0 || v == 1 {
			force = types.BoolValue(v == 1)
		}
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			force = types.BoolValue(b)
		}
	}
	return types.ObjectValueMust(queueWorkerAttrTypes, map[string]attr.Value{
		"tries":   num("tries"),
		"backoff": num("backoff"),
		"timeout": num("timeout"),
		"force":   force,
	})
}

// queueWorker finds the worker Laravel Cloud runs for a managed queue and
// decodes its config.
func (r *InstanceResource) queueWorker(ctx context.Context, instanceID string) (*client.BackgroundProcessData, map[string]any, error) {
	processes, err := r.client.ListBackgroundProcesses(ctx, instanceID)
	if err != nil {
		return nil, nil, err
	}
	for i := range processes {
		if processes[i].Attributes.ProcessType != "worker" {
			continue
		}
		cfg, err := decodeWorkerConfig(processes[i].Attributes.Config)
		if err != nil {
			return nil, nil, fmt.Errorf("reading the config of worker %s: %w", processes[i].ID, err)
		}
		return &processes[i], cfg, nil
	}
	return nil, nil, fmt.Errorf("managed queue %s has no worker", instanceID)
}

// updateQueueWorker sets the worker's options to the attribute's. The API
// replaces the whole config, and requires the connection and queue the
// platform manages, so those are sent back as the worker has them.
func (r *InstanceResource) updateQueueWorker(ctx context.Context, instanceID string, worker types.Object) error {
	process, current, err := r.queueWorker(ctx, instanceID)
	if err != nil {
		return err
	}
	cfg := queueWorkerOptions(worker)
	for _, k := range []string{"connection", "queue"} {
		if v, ok := current[k]; ok {
			cfg[k] = v
		}
	}
	_, err = r.client.UpdateBackgroundProcess(ctx, process.ID, client.UpdateBackgroundProcessRequest{Config: cfg})
	return err
}
