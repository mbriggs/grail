package account

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/channels"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

const importProgress web.View[*ImportsController, chat.ImportRun] = "account/imports/show.html.grail"

type ImportsController struct {
	uploads *web.UploadLimit
	BaseController
}

func (c ImportsController) actions() web.Actions {
	c.Paths, c.Heading = paths.EditAccount, "Bring your past conversations"
	newPage := web.Page("account/imports/new", (*ImportsController).Alert)
	c.LoadViews(newPage, importProgress)
	return web.BindActions(c, web.Methods[*ImportsController]{
		New: newPage.Run, Create: (*ImportsController).Create, Show: web.WithID((*ImportsController).Show),
		Member: web.Custom[*ImportsController]{"POST retry": web.WithID((*ImportsController).Retry)},
	}, web.HTMLOnly)
}

func (*ImportsController) Filters() web.Filters[*ImportsController] {
	return web.Filters[*ImportsController]{
		{Before: (*ImportsController).requireAdmin},
		{Before: (*ImportsController).running, Except: []string{"Show"}},
	}
}

func (c *ImportsController) running(ctx context.Context) (web.Response, error) {
	run, err := chat.RunningImport(ctx, c.DB)
	if err != nil || run == nil {
		return nil, err
	}
	return c.Redirect(importPaths.Show(run.ID), 302), nil
}

func (c *ImportsController) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	var file *storage.Upload
	var err error
	if r.Header.Get("Content-Type") == "application/octet-stream" {
		release, busy := c.uploads.Try()
		if busy != nil {
			return busy, nil
		}
		defer release()
		file, err = storage.SpoolUpload(r.Body, "export", "", chat.MaxImportBytes)
	} else {
		header, ok := web.SingleFile(r, "import[export]", chat.MaxImportBytes)
		if !ok || header == nil {
			return web.Head(400), nil
		}
		file, err = storage.OpenUpload(header)
	}
	if err != nil {
		return nil, err
	}
	defer func() { report.Send(ctx, file.Close(), report.Options{Source: "campfire.import"}) }()
	return c.progress(chat.StartImport(ctx, c.DB, c.UserID, file))
}

func (c *ImportsController) Retry(ctx context.Context, id int64) (web.Response, error) {
	return c.progress(chat.RetryImport(ctx, c.Store, c.UserID, id))
}

func (c *ImportsController) progress(id int64, err error) (web.Response, error) {
	return c.moderated(importPaths.Show(id), err)
}

func (c *ImportsController) Show(ctx context.Context, id int64) (web.Response, error) {
	run, err := chat.ImportProgress(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	if run.Status == "completed" {
		path, err := controllers.RoomPath(chat.FirstRoom(ctx, c.DB, c.UserID))
		if err != nil {
			return nil, err
		}
		return c.Redirect(path, 302), nil
	}
	c.Heading = "Importing"
	return web.Render(c, importProgress, run, 200), nil
}

func (c *ImportsController) RetryPath(id int64) string { return importPaths.Show(id) + "/retry" }

func (*ImportsController) Progress() channels.ImportStream { return channels.ImportStream{} }

func (*ImportsController) ImportsPath() string { return paths.ImportsPath }

func (*ImportsController) ImportHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Bring your past conversations. Move your channels, people and messages over from Slack or Discord: drop your export below, or choose a file. From Slack: in Workspace settings, open Import/Export Data and export your workspace. You'll get a .zip. From Discord: export your channels as JSON with DiscordChatExporter, with “Download assets” on so files come along, then upload a file or a .zip of them.",
		Spanish:    "Trae tus conversaciones anteriores. Pasa tus canales, personas y mensajes desde Slack o Discord: suelta tu exportación abajo o elige un archivo. Desde Slack: en la configuración del espacio de trabajo, abre Importar/Exportar datos y exporta tu espacio de trabajo. Obtendrás un .zip. Desde Discord: exporta tus canales como JSON con DiscordChatExporter, con “Download assets” activado para que se incluyan los archivos, y sube un archivo o un .zip con ellos.",
		French:     "Importez vos anciennes conversations. Transférez vos canaux, vos membres et vos messages depuis Slack ou Discord : déposez votre export ci-dessous ou choisissez un fichier. Depuis Slack : dans les paramètres de l'espace de travail, ouvrez Importer/Exporter des données et exportez votre espace de travail. Vous obtiendrez un .zip. Depuis Discord : exportez vos canaux en JSON avec DiscordChatExporter, avec « Download assets » activé pour inclure les fichiers, puis importez un fichier ou un .zip de ces fichiers.",
		Hindi:      "अपनी पुरानी बातचीत लाएँ। Slack या Discord से अपने चैनल, लोग और संदेश ले आएँ: अपना एक्सपोर्ट नीचे छोड़ें या कोई फ़ाइल चुनें। Slack से: वर्कस्पेस सेटिंग्स में Import/Export Data खोलें और अपना वर्कस्पेस एक्सपोर्ट करें। आपको एक .zip मिलेगी। Discord से: DiscordChatExporter से अपने चैनल JSON के रूप में एक्सपोर्ट करें, “Download assets” चालू रखें ताकि फ़ाइलें भी आ जाएँ, फिर एक फ़ाइल या उनकी .zip अपलोड करें।",
		German:     "Bringen Sie Ihre bisherigen Unterhaltungen mit. Übernehmen Sie Ihre Kanäle, Personen und Nachrichten aus Slack oder Discord: Legen Sie Ihren Export unten ab oder wählen Sie eine Datei. Aus Slack: Öffnen Sie in den Workspace-Einstellungen „Daten importieren/exportieren“ und exportieren Sie Ihren Workspace. Sie erhalten eine .zip-Datei. Aus Discord: Exportieren Sie Ihre Kanäle mit DiscordChatExporter als JSON, mit aktiviertem „Download assets“, damit Dateien mitkommen, und laden Sie eine Datei oder eine .zip-Datei davon hoch.",
		Portuguese: "Traga suas conversas anteriores. Mova seus canais, pessoas e mensagens do Slack ou do Discord: solte sua exportação abaixo ou escolha um arquivo. Do Slack: nas configurações do espaço de trabalho, abra Importar/Exportar dados e exporte seu espaço de trabalho. Você receberá um .zip. Do Discord: exporte seus canais como JSON com o DiscordChatExporter, com “Download assets” ativado para incluir os arquivos, e envie um arquivo ou um .zip deles.",
		Japanese:   "これまでの会話を持ってきましょう。Slack や Discord からチャンネル、メンバー、メッセージを移せます。エクスポートを下にドロップするか、ファイルを選んでください。Slack から: ワークスペースの設定で「データのインポート/エクスポート」を開き、ワークスペースをエクスポートします。.zip ファイルが届きます。Discord から: DiscordChatExporter で「Download assets」をオンにしてチャンネルを JSON としてエクスポートし、そのファイルか .zip をアップロードします。",
	}
}

func (*ImportsController) ProgressHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Bringing your conversations over. You'll go to All Talk when it's done.",
		Spanish:    "Trayendo tus conversaciones. Irás a All Talk cuando termine.",
		French:     "Import de vos conversations en cours. Vous serez redirigé vers All Talk une fois terminé.",
		Hindi:      "आपकी बातचीत लाई जा रही है। पूरा होने पर आप All Talk पर पहुँच जाएँगे।",
		German:     "Ihre Unterhaltungen werden übernommen. Wenn es fertig ist, gelangen Sie zu All Talk.",
		Portuguese: "Trazendo suas conversas. Você irá para All Talk quando terminar.",
		Japanese:   "会話を移しています。完了すると All Talk に移動します。",
	}
}

func (*ImportsController) Reason(failure string) helpers.Translations {
	switch failure {
	case "unreadable":
		return helpers.Translations{
			English:    "This isn't a Slack or Discord export",
			Spanish:    "Esto no es una exportación de Slack o Discord",
			French:     "Ce n'est pas un export Slack ou Discord",
			Hindi:      "यह Slack या Discord का एक्सपोर्ट नहीं है",
			German:     "Das ist kein Export aus Slack oder Discord",
			Portuguese: "Isto não é uma exportação do Slack ou do Discord",
			Japanese:   "これは Slack や Discord のエクスポートではありません",
		}
	case "stalled":
		return helpers.Translations{
			English:    "The import stopped making progress. Try again to pick up where it left off.",
			Spanish:    "La importación dejó de avanzar. Vuelve a intentarlo para continuar donde se quedó.",
			French:     "L'import ne progresse plus. Réessayez pour reprendre là où il s'est arrêté.",
			Hindi:      "इम्पोर्ट आगे नहीं बढ़ रहा है। जहाँ रुका था वहीं से जारी रखने के लिए फिर से कोशिश करें।",
			German:     "Der Import kommt nicht mehr voran. Versuchen Sie es erneut, um dort weiterzumachen, wo er aufgehört hat.",
			Portuguese: "A importação parou de avançar. Tente novamente para continuar de onde parou.",
			Japanese:   "インポートが進まなくなりました。もう一度試すと、止まったところから再開します。",
		}
	case "too_large":
		return helpers.Translations{
			English:    "One of the files in this export is too large to read (over 16 MB)",
			Spanish:    "Uno de los archivos de esta exportación es demasiado grande para leerlo (más de 16 MB)",
			French:     "L'un des fichiers de cet export est trop volumineux pour être lu (plus de 16 Mo)",
			Hindi:      "इस एक्सपोर्ट की एक फ़ाइल पढ़ने के लिए बहुत बड़ी है (16 MB से ज़्यादा)",
			German:     "Eine der Dateien in diesem Export ist zu groß zum Lesen (über 16 MB)",
			Portuguese: "Um dos arquivos desta exportação é grande demais para ser lido (mais de 16 MB)",
			Japanese:   "このエクスポート内のファイルの一つが大きすぎて読み込めません（16 MB超）",
		}
	default:
		return helpers.Translations{
			English:    "Something went wrong while importing. Try again to pick up where it left off.",
			Spanish:    "Algo salió mal durante la importación. Vuelve a intentarlo para continuar donde se quedó.",
			French:     "Un problème est survenu pendant l'import. Réessayez pour reprendre là où il s'est arrêté.",
			Hindi:      "इम्पोर्ट करते समय कुछ गड़बड़ हो गई। जहाँ रुका था वहीं से जारी रखने के लिए फिर से कोशिश करें।",
			German:     "Beim Importieren ist etwas schiefgelaufen. Versuchen Sie es erneut, um dort weiterzumachen, wo er aufgehört hat.",
			Portuguese: "Algo deu errado durante a importação. Tente novamente para continuar de onde parou.",
			Japanese:   "インポート中に問題が発生しました。もう一度試すと、止まったところから再開します。",
		}
	}
}
