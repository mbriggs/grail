// Package locale holds Stockroom's editor and staff messages.
package locale

import (
	"fmt"
	"time"

	"github.com/mbriggs/grail/model"
	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/message/catalog"
)

type Messages struct {
	printer                      *message.Printer
	Language, Brand, AllProducts string
}

var french = map[string]string{
	"New product":           "Nouveau produit",
	"Edit product":          "Modifier le produit",
	"Create product":        "Enregistrer",
	"Save changes":          "Enregistrer",
	"Cancel":                "Annuler",
	"Reload latest version": "Recharger la dernière version",
	"Product name":          "Nom du produit",
	"Inventory count":       "Quantité en stock",
	"Invalid edit version.": "Version invalide.",
	"This product changed. Reload the latest version before saving.": "Ce produit a changé. Rechargez la dernière version avant de sauvegarder.",
}

var productErrors = map[string]string{
	"multiple":                       "Soumettez une seule valeur.",
	"unexpected_file":                "Entrez du texte au lieu d’un fichier.",
	"inventory_count.not_an_integer": "Entrez un nombre entier.",
	"name.blank":                     "Entrez un nom de produit.",
	"inventory_count.invalid":        "La quantité en stock ne peut pas être négative.",
	"name.invalid":                   "Entrez un nom de produit valide.",
}

var english, canadian = printers()

func printers() (Messages, Messages) {
	c := catalog.NewBuilder()
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(c.SetString(language.French, "subject", "Échec des avis de retour en stock pour %s"))
	must(c.SetString(language.English, "subject", "Restock delivery failures for %s"))
	must(c.Set(language.English, "delivery", plural.Selectf(1, "%d",
		"one", "Batch %[3]s failed to deliver %[1]d notification out of %[2]d for /products/%[4]s",
		"other", "Batch %[3]s failed to deliver %[1]d notifications out of %[2]d for /products/%[4]s")))
	must(c.Set(language.CanadianFrench, "delivery", plural.Selectf(1, "%d",
		"one", "Lot %[3]s terminé le %[5]s. %[1]d avis non livré sur %[2]d. /products/%[4]s",
		"other", "Lot %[3]s terminé le %[5]s. %[1]d avis non livrés sur %[2]d. /products/%[4]s")))
	return Messages{Language: "en", Brand: "Grail store", AllProducts: "All products", printer: message.NewPrinter(language.English, message.Catalog(c))},
		Messages{Language: "fr-CA", Brand: "Boutique Grail", AllProducts: "Tous les produits", printer: message.NewPrinter(language.CanadianFrench, message.Catalog(c))}
}

// For selects a supported staff locale. Unrecognized locales use English.
func For(code string) Messages {
	if code == "fr-CA" {
		return canadian
	}
	return english
}

func (m Messages) French() bool { return m.Language == "fr-CA" }

// Text takes English source copy. An untranslated label stays intact.
func (m Messages) Text(source string) string {
	if m.French() {
		if text, ok := french[source]; ok {
			return text
		}
	}
	return source
}

// ProductError tries the attribute before the model. An empty result
// leaves the original validation message in web.Form.
func (m Messages) ProductError(issue model.Issue) string {
	if !m.French() {
		return ""
	}
	if text, ok := productErrors[issue.Field+"."+issue.Code]; ok {
		return text
	}
	return productErrors[issue.Code]
}

func (m Messages) Subject(name string) string { return m.printer.Sprintf("subject", name) }

// Delivery groups human counts but keeps identifiers unchanged.
func (m Messages) Delivery(failed, total, batch, product int64, at time.Time) string {
	return m.printer.Sprintf("delivery", failed, total, fmt.Sprint(batch), fmt.Sprint(product), at.Format("2006-01-02 à 15 h 04 MST"))
}
