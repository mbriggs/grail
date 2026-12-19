package helpers

import "github.com/mbriggs/grail/examples/campfire/chat"

type EmojiHelper struct{}
type emojiProblem struct {
	Field string
	Help  Translations
	Shown bool
}

func (h EmojiHelper) EmojiProblems(message string) []emojiProblem {
	problems := []emojiProblem{
		{"type", h.EmojiTypeError(), message == chat.ErrEmojiImage.Error()},
		{"size", h.EmojiSizeError(), message == chat.ErrEmojiSize.Error()},
	}
	switch message {
	case chat.ErrEmojiName.Error():
		return append(problems, emojiProblem{"name", h.EmojiNameError(), true})
	case chat.ErrEmojiTaken.Error():
		return append(problems, emojiProblem{"name", h.EmojiTakenError(), true})
	}
	return problems
}

func (EmojiHelper) EmojiHelp() Translations {
	return Translations{
		English:    "Custom emoji. Type : and a name to use one.",
		Spanish:    "Emoji personalizados. Escribe : y un nombre para usar uno.",
		French:     "Emoji personnalisés. Tapez : suivi d'un nom pour en utiliser un.",
		Hindi:      "कस्टम इमोजी। किसी एक का उपयोग करने के लिए : और उसका नाम टाइप करें।",
		German:     "Eigene Emoji. Tippen Sie : und einen Namen, um eines zu verwenden.",
		Portuguese: "Emoji personalizados. Digite : e um nome para usar um.",
		Japanese:   "カスタム絵文字。: と名前を入力すると使えます。",
	}
}

func (EmojiHelper) EmojiNameHelp() Translations {
	return Translations{
		English:    "Name the emoji",
		Spanish:    "Nombrar el emoji",
		French:     "Nommez l'emoji",
		Hindi:      "इमोजी का नाम दें",
		German:     "Geben Sie dem Emoji einen Namen",
		Portuguese: "Dê um nome ao emoji",
		Japanese:   "絵文字に名前を付ける",
	}
}

func (EmojiHelper) EmojiTypeError() Translations {
	return Translations{
		English:    "Use a PNG, GIF, JPEG or WebP image",
		Spanish:    "Usa una imagen PNG, GIF, JPEG o WebP",
		French:     "Utilisez une image PNG, GIF, JPEG ou WebP",
		Hindi:      "PNG, GIF, JPEG या WebP छवि का उपयोग करें",
		German:     "Verwenden Sie ein PNG-, GIF-, JPEG- oder WebP-Bild",
		Portuguese: "Use uma imagem PNG, GIF, JPEG ou WebP",
		Japanese:   "PNG、GIF、JPEG、WebP の画像を使ってください",
	}
}

func (EmojiHelper) EmojiSizeError() Translations {
	return Translations{
		English:    "Use an image smaller than 128 KB",
		Spanish:    "Usa una imagen de menos de 128 KB",
		French:     "Utilisez une image de moins de 128 Ko",
		Hindi:      "128 KB से छोटी छवि का उपयोग करें",
		German:     "Verwenden Sie ein Bild unter 128 KB",
		Portuguese: "Use uma imagem menor que 128 KB",
		Japanese:   "128 KB 未満の画像を使ってください",
	}
}

func (EmojiHelper) EmojiTakenError() Translations {
	return Translations{
		English:    "That name is taken",
		Spanish:    "Ese nombre ya está en uso",
		French:     "Ce nom est déjà utilisé",
		Hindi:      "यह नाम पहले से लिया जा चुका है",
		German:     "Dieser Name ist bereits vergeben",
		Portuguese: "Esse nome já está em uso",
		Japanese:   "その名前は使われています",
	}
}

func (EmojiHelper) EmojiNameError() Translations {
	return Translations{
		English:    "Use up to 14 letters, numbers, - + or _",
		Spanish:    "Usa hasta 14 letras, números, - + o _",
		French:     "Utilisez jusqu'à 14 lettres, chiffres, - + ou _",
		Hindi:      "अधिकतम 14 अक्षर, संख्याएँ, - + या _ का उपयोग करें",
		German:     "Verwenden Sie bis zu 14 Buchstaben, Ziffern, - + oder _",
		Portuguese: "Use até 14 letras, números, - + ou _",
		Japanese:   "14 文字以内の英字、数字、- + _ を使ってください",
	}
}
