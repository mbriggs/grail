package web

import "github.com/mbriggs/grail/examples/campfire/web/helpers"

func (*RoomForms) RoomNameHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Name the room",
		Spanish:    "Nombrar la sala",
		French:     "Nommez la salle",
		Hindi:      "कमरे का नाम दें",
		German:     "Geben Sie dem Raum einen Namen",
		Portuguese: "Dê um nome a essa sala",
		Japanese:   "ルームに名前を付ける",
	}
}
