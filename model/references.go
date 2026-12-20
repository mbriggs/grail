package model

import "context"

// References lists existence checks in validation order. Bind each Exists
// method to a scope that the caller is allowed to reference. Pass the write
// transaction to Validate so a check and the following save use one handle.
type References[T, DB any] []struct {
	Field   Attribute[T]
	Exists  func(context.Context, DB) (bool, error)
	Message string
}

// Validate collects all missing references. A failed lookup takes precedence
// over any validation messages already collected.
func (refs References[T, DB]) Validate(ctx context.Context, db DB) error {
	var errs Errors[T]
	for _, ref := range refs {
		ok, err := ref.Exists(ctx, db)
		if err != nil {
			return err
		}
		if !ok {
			errs.Add(ref.Field, ref.Message)
		}
	}
	return errs.Err()
}
