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

func UserFields[T any](names ...string) params.Selection[T] {
	fields := []model.Attribute[T]{model.Field[T, *multipart.FileHeader]("avatar")}
	for _, name := range names {
		fields = append(fields, model.Field[T, string](name))
	}
	return params.Permit(fields...).WithRoot("user").Must()
}
