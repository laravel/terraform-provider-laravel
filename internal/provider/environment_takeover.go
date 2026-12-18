package provider

import (
	"sync"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// takeovers records, for each configured provider, the environments
// laravel_cloud_environment took over in Create, so that Delete can tell one
// it must not delete.
//
// A create_before_destroy replacement creates the new instance before it
// destroys the old one. Create takes over an existing environment with the
// same name, so the new instance takes over the very environment the old one
// manages, and deleting the old instance would delete it. Terraform gives that
// Create no sign that it is part of a replacement. But it runs the Create and
// the old instance's Delete in the same apply, against the same provider
// instance, since it starts one instance per provider configuration in a run,
// and so with the same client. The record is keyed by that client, so it lasts
// as long as the provider instance.
var takeovers sync.Map // *client.Client -> *sync.Map of environment ID -> struct{}

// recordTakeover notes that Create took over environment id.
func recordTakeover(c *client.Client, id string) {
	ids, _ := takeovers.LoadOrStore(c, &sync.Map{})
	ids.(*sync.Map).Store(id, struct{}{})
}

// tookOver reports whether Create took over environment id earlier in this
// run.
func tookOver(c *client.Client, id string) bool {
	ids, ok := takeovers.Load(c)
	if !ok {
		return false
	}
	_, ok = ids.(*sync.Map).Load(id)
	return ok
}
