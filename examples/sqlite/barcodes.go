package sqlite

import (
	"regexp"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

const maxBarcodes = 8

func (locationPage) BarcodeLimit() int { return maxBarcodes }

var barcodeDigits = regexp.MustCompile(`^[0-9]{1,32}$`)

type barcodeFields struct {
	Code string `form:"code" label:"Barcode"`
}

func (in barcodeFields) Validate() model.Errors[inventory.Barcode] {
	var issues model.Errors[inventory.Barcode]
	if !barcodeDigits.MatchString(in.Code) {
		issues.Add(inventory.Barcodes.Code, "Enter 1 to 32 digits.")
	}
	return issues
}

var barcodeForms = web.ChildRecordForm[inventory.Barcode, barcodeFields](web.ChildOptions{
	Name: "barcodes", Limit: maxBarcodes, Remove: "Remove barcode",
})
