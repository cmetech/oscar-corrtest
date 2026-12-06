package runtime

import (
	"context"

	"github.com/cmetech/oscar-corrtest/internal/kitpack"
)

// VerifyKit checks the target's pack load receipt against a trusted kit archive lock.
// It only reads; it never installs, loads or unloads.
func (r *Runtime) VerifyKit(ctx context.Context, targetID string, lock kitpack.Lock) (kitpack.Receipt, error) {
	target, err := r.GetTarget(ctx, targetID)
	if err != nil {
		return kitpack.Receipt{}, err
	}
	client, err := r.newOSCARClient(target)
	if err != nil {
		return kitpack.Receipt{}, err
	}
	return kitpack.Verify(ctx, client, lock)
}
