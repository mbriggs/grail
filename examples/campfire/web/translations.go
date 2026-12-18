package web

// The seven languages offered by Campfire's inline translation menus.
type translations struct {
	English, Spanish, French, Hindi, German, Portuguese, Japanese string
}

func (ApplicationHelper) NameHelp() translations {
	return translations{
		English:    "Enter your name",
		Spanish:    "Introduce tu nombre",
		French:     "Entrez votre nom",
		Hindi:      "अपना नाम दर्ज करें",
		German:     "Geben Sie Ihren Namen ein",
		Portuguese: "Insira seu nome",
		Japanese:   "お名前を入力してください",
	}
}

func (ApplicationHelper) EmailHelp() translations {
	return translations{
		English:    "Enter your email address",
		Spanish:    "Introduce tu correo electrónico",
		French:     "Entrez votre adresse courriel",
		Hindi:      "अपना ईमेल पता दर्ज करें",
		German:     "Geben Sie Ihre E-Mail-Adresse ein",
		Portuguese: "Insira seu endereço de email",
		Japanese:   "メールアドレスを入力してください",
	}
}

func (ApplicationHelper) PasswordHelp() translations {
	return translations{
		English:    "Enter your password",
		Spanish:    "Introduce tu contraseña",
		French:     "Saisissez votre mot de passe",
		Hindi:      "अपना पासवर्ड दर्ज करें",
		German:     "Geben Sie Ihr Passwort ein",
		Portuguese: "Insira sua senha",
		Japanese:   "パスワードを入力してください",
	}
}

func (*Imports) ImportHelp() translations {
	return translations{
		English:    "Bring your past conversations. Move your channels, people and messages over from Slack or Discord: drop your export below, or choose a file. From Slack: in Workspace settings, open Import/Export Data and export your workspace. You'll get a .zip. From Discord: export your channels as JSON with DiscordChatExporter, with “Download assets” on so files come along, then upload a file or a .zip of them.",
		Spanish:    "Trae tus conversaciones anteriores. Pasa tus canales, personas y mensajes desde Slack o Discord: suelta tu exportación abajo o elige un archivo. Desde Slack: en la configuración del espacio de trabajo, abre Importar/Exportar datos y exporta tu espacio de trabajo. Obtendrás un .zip. Desde Discord: exporta tus canales como JSON con DiscordChatExporter, con “Download assets” activado para que se incluyan los archivos, y sube un archivo o un .zip con ellos.",
		French:     "Importez vos anciennes conversations. Transférez vos canaux, vos membres et vos messages depuis Slack ou Discord : déposez votre export ci-dessous ou choisissez un fichier. Depuis Slack : dans les paramètres de l'espace de travail, ouvrez Importer/Exporter des données et exportez votre espace de travail. Vous obtiendrez un .zip. Depuis Discord : exportez vos canaux en JSON avec DiscordChatExporter, avec « Download assets » activé pour inclure les fichiers, puis importez un fichier ou un .zip de ces fichiers.",
		Hindi:      "अपनी पुरानी बातचीत लाएँ। Slack या Discord से अपने चैनल, लोग और संदेश ले आएँ: अपना एक्सपोर्ट नीचे छोड़ें या कोई फ़ाइल चुनें। Slack से: वर्कस्पेस सेटिंग्स में Import/Export Data खोलें और अपना वर्कस्पेस एक्सपोर्ट करें। आपको एक .zip मिलेगी। Discord से: DiscordChatExporter से अपने चैनल JSON के रूप में एक्सपोर्ट करें, “Download assets” चालू रखें ताकि फ़ाइलें भी आ जाएँ, फिर एक फ़ाइल या उनकी .zip अपलोड करें।",
		German:     "Bringen Sie Ihre bisherigen Unterhaltungen mit. Übernehmen Sie Ihre Kanäle, Personen und Nachrichten aus Slack oder Discord: Legen Sie Ihren Export unten ab oder wählen Sie eine Datei. Aus Slack: Öffnen Sie in den Workspace-Einstellungen „Daten importieren/exportieren“ und exportieren Sie Ihren Workspace. Sie erhalten eine .zip-Datei. Aus Discord: Exportieren Sie Ihre Kanäle mit DiscordChatExporter als JSON, mit aktiviertem „Download assets“, damit Dateien mitkommen, und laden Sie eine Datei oder eine .zip-Datei davon hoch.",
		Portuguese: "Traga suas conversas anteriores. Mova seus canais, pessoas e mensagens do Slack ou do Discord: solte sua exportação abaixo ou escolha um arquivo. Do Slack: nas configurações do espaço de trabalho, abra Importar/Exportar dados e exporte seu espaço de trabalho. Você receberá um .zip. Do Discord: exporte seus canais como JSON com o DiscordChatExporter, com “Download assets” ativado para incluir os arquivos, e envie um arquivo ou um .zip deles.",
		Japanese:   "これまでの会話を持ってきましょう。Slack や Discord からチャンネル、メンバー、メッセージを移せます。エクスポートを下にドロップするか、ファイルを選んでください。Slack から: ワークスペースの設定で「データのインポート/エクスポート」を開き、ワークスペースをエクスポートします。.zip ファイルが届きます。Discord から: DiscordChatExporter で「Download assets」をオンにしてチャンネルを JSON としてエクスポートし、そのファイルか .zip をアップロードします。",
	}
}

func (*Imports) ProgressHelp() translations {
	return translations{
		English:    "Bringing your conversations over. You'll go to All Talk when it's done.",
		Spanish:    "Trayendo tus conversaciones. Irás a All Talk cuando termine.",
		French:     "Import de vos conversations en cours. Vous serez redirigé vers All Talk une fois terminé.",
		Hindi:      "आपकी बातचीत लाई जा रही है। पूरा होने पर आप All Talk पर पहुँच जाएँगे।",
		German:     "Ihre Unterhaltungen werden übernommen. Wenn es fertig ist, gelangen Sie zu All Talk.",
		Portuguese: "Trazendo suas conversas. Você irá para All Talk quando terminar.",
		Japanese:   "会話を移しています。完了すると All Talk に移動します。",
	}
}

func (*Imports) Reason(failure string) translations {
	switch failure {
	case "unreadable":
		return translations{
			English:    "This isn't a Slack or Discord export",
			Spanish:    "Esto no es una exportación de Slack o Discord",
			French:     "Ce n'est pas un export Slack ou Discord",
			Hindi:      "यह Slack या Discord का एक्सपोर्ट नहीं है",
			German:     "Das ist kein Export aus Slack oder Discord",
			Portuguese: "Isto não é uma exportação do Slack ou do Discord",
			Japanese:   "これは Slack や Discord のエクスポートではありません",
		}
	case "stalled":
		return translations{
			English:    "The import stopped making progress. Try again to pick up where it left off.",
			Spanish:    "La importación dejó de avanzar. Vuelve a intentarlo para continuar donde se quedó.",
			French:     "L'import ne progresse plus. Réessayez pour reprendre là où il s'est arrêté.",
			Hindi:      "इम्पोर्ट आगे नहीं बढ़ रहा है। जहाँ रुका था वहीं से जारी रखने के लिए फिर से कोशिश करें।",
			German:     "Der Import kommt nicht mehr voran. Versuchen Sie es erneut, um dort weiterzumachen, wo er aufgehört hat.",
			Portuguese: "A importação parou de avançar. Tente novamente para continuar de onde parou.",
			Japanese:   "インポートが進まなくなりました。もう一度試すと、止まったところから再開します。",
		}
	case "too_large":
		return translations{
			English:    "One of the files in this export is too large to read",
			Spanish:    "Uno de los archivos de esta exportación es demasiado grande para leerlo",
			French:     "L'un des fichiers de cet export est trop volumineux pour être lu",
			Hindi:      "इस एक्सपोर्ट की एक फ़ाइल पढ़ने के लिए बहुत बड़ी है",
			German:     "Eine der Dateien in diesem Export ist zu groß zum Lesen",
			Portuguese: "Um dos arquivos desta exportação é grande demais para ser lido",
			Japanese:   "このエクスポート内のファイルの一つが大きすぎて読み込めません",
		}
	default:
		return translations{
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

func (ApplicationHelper) ChangePasswordHelp() translations {
	return translations{
		English: "Change password", Spanish: "Cambiar contraseña", French: "Changer le mot de passe",
		Hindi: "पासवर्ड बदलें", German: "Passwort ändern", Portuguese: "Alterar senha", Japanese: "パスワードを変更",
	}
}

func (ApplicationHelper) BrowserHelp() translations {
	return translations{
		English:    "Upgrade to a supported web browser. Campfire requires a modern web browser. Please use one of the browsers listed below and make sure auto-updates are enabled.",
		Spanish:    "Actualiza a un navegador web compatible. Campfire requiere un navegador web moderno. Utiliza uno de los navegadores listados a continuación y asegúrate de que las actualizaciones automáticas estén habilitadas.",
		French:     "Mettez à jour vers un navigateur web pris en charge. Campfire nécessite un navigateur web moderne. Veuillez utiliser l'un des navigateurs répertoriés ci-dessous et assurez-vous que les mises à jour automatiques sont activées.",
		Hindi:      "समर्थित वेब ब्राउज़र में अपग्रेड करें। Campfire को एक आधुनिक वेब ब्राउज़र की आवश्यकता है। कृपया नीचे सूचीबद्ध ब्राउज़रों में से कोई एक का उपयोग करें और सुनिश्चित करें कि स्वचालित अपडेट्स सक्षम हैं।",
		German:     "Aktualisieren Sie auf einen unterstützten Webbrowser. Campfire erfordert einen modernen Webbrowser. Verwenden Sie bitte einen der unten aufgeführten Browser und stellen Sie sicher, dass automatische Updates aktiviert sind.",
		Portuguese: "Atualize para um navegador compatível. O Campfire requer um navegador moderno. Por favor, use um dos navegadores listados abaixo e certifique-se de que as atualizações automáticas estão ativadas.",
		Japanese:   "サポートされたウェブブラウザーにアップグレードしてください。Campfireはモダンなウェブブラウザーが必要です。下記のブラウザーのいずれかを使用し、自動更新が有効になっていることを確認してください。",
	}
}

func (*Profiles) CurrentPasswordHelp() translations {
	return translations{
		English:    "Enter your current password",
		Spanish:    "Introduce tu contraseña actual",
		French:     "Saisissez votre mot de passe actuel",
		Hindi:      "अपना वर्तमान पासवर्ड दर्ज करें",
		German:     "Geben Sie Ihr aktuelles Passwort ein",
		Portuguese: "Insira sua senha atual",
		Japanese:   "現在のパスワードを入力してください",
	}
}

func (*Profiles) BioHelp() translations {
	return translations{
		English:    "Enter a few words about yourself.",
		Spanish:    "Ingresa algunas palabras sobre ti mismo.",
		French:     "Saisissez quelques mots à propos de vous-même.",
		Hindi:      "अपने बारे में कुछ शब्द लिखें.",
		German:     "Geben Sie ein paar Worte über sich selbst ein.",
		Portuguese: "Insira alguma palavras sobre você.",
		Japanese:   "ご自分について簡単に記入してください。",
	}
}

func (*Account) AccountNameHelp() translations {
	return translations{
		English: "Name this account", Spanish: "Nombre de esta cuenta", French: "Nommez ce compte",
		Hindi: "इस खाते का नाम दें", German: "Benennen Sie dieses Konto", Portuguese: "Dê um nome a essa conta", Japanese: "アカウントに名前を付ける",
	}
}

func (*RoomForms) RoomNameHelp() translations {
	return translations{
		English:    "Name the room",
		Spanish:    "Nombrar la sala",
		French:     "Nommez la salle",
		Hindi:      "कमरे का नाम दें",
		German:     "Geben Sie dem Raum einen Namen",
		Portuguese: "Dê um nome a essa sala",
		Japanese:   "ルームに名前を付ける",
	}
}

func (*CustomStyles) StyleHelp() translations {
	return translations{
		English:    "Add custom CSS styles. Use Caution: you could break things.",
		Spanish:    "Agrega estilos CSS personalizados. Usa precaución: podrías romper cosas.",
		French:     "Ajoutez des styles CSS personnalisés. Utilisez avec précaution : vous pourriez casser des choses.",
		Hindi:      "कस्टम CSS स्टाइल जोड़ें। सावधानी बरतें: आप चीज़ों को तोड़ सकते हैं।",
		German:     "Fügen Sie benutzerdefinierte CSS-Stile hinzu. Vorsicht: Sie könnten Dinge kaputt machen.",
		Portuguese: "Adicione estilos CSS personalizados. Use com cuidado: você pode quebrar coisas.",
		Japanese:   "カスタムCSSスタイルを追加。注意: サイトが壊れる可能性があります。",
	}
}

func (*Bots) BotNameHelp() translations {
	return translations{
		English:    "Name the bot",
		Spanish:    "Nombrar al bot",
		French:     "Nommer le bot",
		Hindi:      "बॉट का नाम दें",
		German:     "Benenne den Bot",
		Portuguese: "Dê um nome ao bot",
		Japanese:   "ボットに名前を付ける",
	}
}

func (*Bots) WebhookHelp() translations {
	return translations{
		English:    "Webhook URL",
		Spanish:    "URL del Webhook",
		French:     "URL du webhook",
		Hindi:      "वेबहुक URL",
		German:     "Webhook-URL",
		Portuguese: "URL do Webhook",
		Japanese:   "Webhook URL",
	}
}

func (*Bots) BotsHelp() translations {
	return translations{
		English:    "Chat bots. With Chat bots, other sites and services can post updates directly to Campfire.",
		Spanish:    "Bots de chat. Con los bots de chat, otros sitios y servicios pueden publicar actualizaciones directamente en Campfire.",
		French:     "Bots de discussion. Avec les bots de discussion, d'autres sites et services peuvent publier des mises à jour directement sur Campfire.",
		Hindi:      "चैट बॉट। चैट बॉट के साथ, अन्य साइटों और सेवाएं सीधे कैम्पफायर में अपडेट पोस्ट कर सकती हैं।",
		German:     "Chat-Bots. Mit Chat-Bots können andere Websites und Dienste Updates direkt in Campfire veröffentlichen.",
		Portuguese: "Chat bots. Com Chat bots, outros sites e serviços podem postar atualizações diretamente no Campfire.",
		Japanese:   "チャットボット。チャットボットを使用すると、他のサイトやサービスがCampfireに直接更新情報を投稿できます。",
	}
}

func (ApplicationHelper) EmojiHelp() translations {
	return translations{
		English:    "Custom emoji. Type : and a name to use one.",
		Spanish:    "Emoji personalizados. Escribe : y un nombre para usar uno.",
		French:     "Emoji personnalisés. Tapez : suivi d'un nom pour en utiliser un.",
		Hindi:      "कस्टम इमोजी। किसी एक का उपयोग करने के लिए : और उसका नाम टाइप करें।",
		German:     "Eigene Emoji. Tippen Sie : und einen Namen, um eines zu verwenden.",
		Portuguese: "Emoji personalizados. Digite : e um nome para usar um.",
		Japanese:   "カスタム絵文字。: と名前を入力すると使えます。",
	}
}

func (ApplicationHelper) EmojiNameHelp() translations {
	return translations{
		English:    "Name the emoji",
		Spanish:    "Nombrar el emoji",
		French:     "Nommez l'emoji",
		Hindi:      "इमोजी का नाम दें",
		German:     "Geben Sie dem Emoji einen Namen",
		Portuguese: "Dê um nome ao emoji",
		Japanese:   "絵文字に名前を付ける",
	}
}

func (ApplicationHelper) EmojiTypeError() translations {
	return translations{
		English:    "Use a PNG, GIF, JPEG or WebP image",
		Spanish:    "Usa una imagen PNG, GIF, JPEG o WebP",
		French:     "Utilisez une image PNG, GIF, JPEG ou WebP",
		Hindi:      "PNG, GIF, JPEG या WebP छवि का उपयोग करें",
		German:     "Verwenden Sie ein PNG-, GIF-, JPEG- oder WebP-Bild",
		Portuguese: "Use uma imagem PNG, GIF, JPEG ou WebP",
		Japanese:   "PNG、GIF、JPEG、WebP の画像を使ってください",
	}
}

func (ApplicationHelper) EmojiSizeError() translations {
	return translations{
		English:    "Use an image smaller than 128 KB",
		Spanish:    "Usa una imagen de menos de 128 KB",
		French:     "Utilisez une image de moins de 128 Ko",
		Hindi:      "128 KB से छोटी छवि का उपयोग करें",
		German:     "Verwenden Sie ein Bild unter 128 KB",
		Portuguese: "Use uma imagem menor que 128 KB",
		Japanese:   "128 KB 未満の画像を使ってください",
	}
}

func (ApplicationHelper) EmojiTakenError() translations {
	return translations{
		English:    "That name is taken",
		Spanish:    "Ese nombre ya está en uso",
		French:     "Ce nom est déjà utilisé",
		Hindi:      "यह नाम पहले से लिया जा चुका है",
		German:     "Dieser Name ist bereits vergeben",
		Portuguese: "Esse nome já está em uso",
		Japanese:   "その名前は使われています",
	}
}

func (ApplicationHelper) EmojiNameError() translations {
	return translations{
		English:    "Use up to 14 letters, numbers, - + or _",
		Spanish:    "Usa hasta 14 letras, números, - + o _",
		French:     "Utilisez jusqu'à 14 lettres, chiffres, - + ou _",
		Hindi:      "अधिकतम 14 अक्षर, संख्याएँ, - + या _ का उपयोग करें",
		German:     "Verwenden Sie bis zu 14 Buchstaben, Ziffern, - + oder _",
		Portuguese: "Use até 14 letras, números, - + ou _",
		Japanese:   "14 文字以内の英字、数字、- + _ を使ってください",
	}
}
