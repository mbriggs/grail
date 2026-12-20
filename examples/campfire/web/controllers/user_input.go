package controllers

import (
	"mime/multipart"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// AvatarUpload adds the optional user[avatar] part to a domain input.
type AvatarUpload struct {
	Photo *multipart.FileHeader `db:"avatar"`
}

// UserFieldsWithAvatar permits the optional photo alongside the fields
// selected by each controller. Verified signups leave email out.
func UserFieldsWithAvatar[T any](fields ...model.Attribute[T]) params.Selection[T] {
	photo := model.Field[T, *multipart.FileHeader]("avatar")
	columns := append([]model.Attribute[T]{photo}, fields...)
	return params.Permit(columns...).WithRoot("user").Must()
}
