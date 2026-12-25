package controllers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/browser"
)

type ApplicationController struct {
	helpers.UserHelper
	web.Controller
	Files   fs.FS
	ViewDir string
	Upgrade *web.ViewSet
	events.Store
	Alerts      *web.FlashStore[Feedback]
	Destination *web.EncryptedCookie[string]
	web.ViewContent
	Heading string
	web.Paths
	Scheme   string
	Version  string
	Revision string
	accounts.Viewer
}

// NewApplicationController prepares the shared browser filters before
// a feature registers its own actions and views.
func NewApplicationController(store events.Store, files fs.FS, devDir string, assets *web.Assets, keys signed.KeyGenerator) (ApplicationController, error) {
	key, err := keys.GenerateKey("campfire flash", 32)
	if err != nil {
		return ApplicationController{}, err
	}
	alerts, err := web.NewFlashStore[Feedback]("alerts", 5*time.Minute, key)
	if err != nil {
		return ApplicationController{}, err
	}
	returnKey, err := keys.GenerateKey("campfire sign-in destination", 32)
	if err != nil {
		return ApplicationController{}, err
	}
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", returnKey)
	if err != nil {
		return ApplicationController{}, err
	}
	return ApplicationController{
		Controller: web.Controller{Assets: assets, Limits: memory.NewCounters(1 << 20)},
		Store:      store, Files: files, ViewDir: devDir,
		Alerts: alerts, Destination: destination,
		Upgrade: web.MustLoadApplicationViews(files, devDir, UpgradePage),
	}, nil
}

// Helpers supplies the bare calls in Campfire's templates.
func (c *ApplicationController) Helpers() helpers.PageHelper {
	return helpers.PageHelper{PageHelper: c.Controller.Helpers()}
}

func (c *ApplicationController) LoadViews(entries ...web.ViewBinding) {
	c.Views = web.MustLoadApplicationViews(c.Files, c.ViewDir, entries...)
}

// TurboError renders a message in the stream template for the failing action.
func TurboError[H ~struct{}](c web.PinnedViews, entry web.View[H, string], message string, status int) (web.Response, error) {
	body, err := web.Renderer(c, entry)(message)
	if err != nil {
		return nil, err
	}
	return web.RenderTurboStream(body, status), nil
}

const SessionCookie web.SessionCookie = "session_token"

// Filters requires sign-in for controllers inheriting ApplicationController.
// Exempt public actions in their controller filters.
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
	return web.Filters[*ApplicationController]{
		{Before: (*ApplicationController).preparePage},
		{Before: (*ApplicationController).checkAddress},
		{Name: "session", Before: (*ApplicationController).requireAuthentication},
		{Before: (*ApplicationController).checkBrowser},
	}
}

func (c *ApplicationController) ThemeMedia(color string) string {
	if c.Scheme == "" {
		return "(prefers-color-scheme: " + color + ")"
	}
	if c.Scheme == color {
		return "all"
	}
	return "not all"
}

func (c *ApplicationController) preparePage(context.Context) (web.Response, error) {
	if cookie, err := c.Request.Cookie("color_scheme"); err == nil && (cookie.Value == "light" || cookie.Value == "dark") {
		c.Scheme = cookie.Value
	}
	c.Header().Set("X-Version", c.Version)
	if c.Revision != "" {
		c.Header().Set("X-Rev", c.Revision)
	}
	return nil, nil
}

func (c *ApplicationController) checkAddress(ctx context.Context) (web.Response, error) {
	r := c.Request
	ctx = accounts.WithDevice(ctx, web.RemoteIP(r), r.UserAgent())
	c.Request = r.WithContext(ctx)
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil, nil
	}
	blocked, err := accounts.AddressBlocked(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	if blocked {
		return web.Head(http.StatusTooManyRequests), nil
	}
	return nil, nil
}

func (c *ApplicationController) requireAuthentication(ctx context.Context) (web.Response, error) {
	r := c.Request
	// Bot credentials must never become part of a browser return URL.
	if c.Query.Has("bot_key") {
		return web.Head(http.StatusForbidden), nil
	}
	viewer, err := accounts.CurrentViewer(ctx, c.DB, SessionCookie.Token(r))
	if errors.Is(err, accounts.ErrUnauthorized) {
		return c.RedirectToLogin(c.SignInPath(), "/"), c.rememberDestination()
	}
	if err != nil {
		return nil, err
	}
	c.Viewer = viewer
	return nil, nil
}

// PushSession lets a browser recognize session rotation without exposing
// the cookie or the digest used to look up the session in the database.
func (c *ApplicationController) PushSession() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("push-session:"+SessionCookie.Token(c.Request))))
}

// Sign-in links can arrive by email or QR code. Keep the destination
// in the requesting browser so it never travels with the link.
func (c *ApplicationController) rememberDestination() error {
	r := c.Request
	dest := r.Header.Get("Sec-Fetch-Dest")
	if r.Method != http.MethodGet || (dest != "" && dest != "document") || r.Header.Get("Turbo-Frame") != "" {
		return nil
	}
	path := r.URL.RequestURI()
	if path != "/" && web.LocalPath(path) {
		err := c.Destination.Set(c, r, path, time.Now().Add(15*time.Minute))
		if !errors.Is(err, web.ErrCookieOverflow) {
			return err
		}
	}
	// A home visit or oversized URL supersedes any previous destination.
	_, err := c.Destination.Take(c, r)
	if errors.Is(err, http.ErrNoCookie) {
		return nil
	}
	return err
}

// Transition prefers an explicit form destination over later requests from other tabs.
func (c *ApplicationController) Transition(token, target string) (web.Response, error) {
	saved, _ := c.Destination.Take(c, c.Request)
	return c.Redirect(cmp.Or(target, saved, "/"), 302), SessionCookie.Set(c, c.Request, token)
}

var supported = browser.Versions{Safari: "17.2", Chrome: "120", Firefox: "121", Opera: "104", BlockIE: true}

type browserChoice struct{ Name, Icon, Minimum string }

const UpgradePage web.View[*ApplicationController, []browserChoice] = "shared/upgrade.html.grail"

func (c *ApplicationController) checkBrowser(context.Context) (web.Response, error) {
	agent := c.Request.UserAgent()
	if supported.Allows(agent) {
		return nil, nil
	}
	c.Heading = "Unsupported browser"
	// Apple Messages sends both names when fetching a link preview.
	agent = strings.ToLower(agent)
	if strings.Contains(agent, "facebookexternalhit") && strings.Contains(agent, "twitterbot") {
		c.Heading = "Campfire"
	}
	c.Header().Set("Cache-Control", "no-store")
	c.Header().Set("Content-Type", "text/html; charset=utf-8")
	return func(w http.ResponseWriter) error {
		return UpgradePage.Execute(w, c.Upgrade.Snapshot(), c, []browserChoice{
			{"Safari", "safari.svg", supported.Safari},
			{"Chrome", "chrome.svg", supported.Chrome},
			{"Firefox", "firefox.svg", supported.Firefox},
			{"Opera", "opera.svg", supported.Opera},
		})
	}, nil
}

// Platform selects help text and device labels. The browser decides whether to offer
// installation and notification permissions.
type platform browser.Info

func (c *ApplicationController) Platform() platform {
	p := browser.Parse(c.Request.UserAgent())
	if p.Browser == "" {
		p.Browser = "browser"
	}
	if p.System == "" {
		p.System = "system"
	}
	return platform(p)
}

func (p platform) AppleMobile() bool { return p.System == "iPhone" || p.System == "iPad" }

func (p platform) ShowInstallHelp() bool {
	switch p.Browser {
	case "Chrome":
		return p.AppleMobile()
	case "Firefox":
		return p.System == "Android" || p.AppleMobile()
	default:
		return true
	}
}

func (*ApplicationController) BrowserHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Upgrade to a supported web browser. Campfire requires a modern web browser. Please use one of the browsers listed below and make sure auto-updates are enabled.",
		Spanish:    "Actualiza a un navegador web compatible. Campfire requiere un navegador web moderno. Utiliza uno de los navegadores listados a continuación y asegúrate de que las actualizaciones automáticas estén habilitadas.",
		French:     "Mettez à jour vers un navigateur web pris en charge. Campfire nécessite un navigateur web moderne. Veuillez utiliser l'un des navigateurs répertoriés ci-dessous et assurez-vous que les mises à jour automatiques sont activées.",
		Hindi:      "समर्थित वेब ब्राउज़र में अपग्रेड करें। Campfire को एक आधुनिक वेब ब्राउज़र की आवश्यकता है। कृपया नीचे सूचीबद्ध ब्राउज़रों में से कोई एक का उपयोग करें और सुनिश्चित करें कि स्वचालित अपडेट्स सक्षम हैं।",
		German:     "Aktualisieren Sie auf einen unterstützten Webbrowser. Campfire erfordert einen modernen Webbrowser. Verwenden Sie bitte einen der unten aufgeführten Browser und stellen Sie sicher, dass automatische Updates aktiviert sind.",
		Portuguese: "Atualize para um navegador compatível. O Campfire requer um navegador moderno. Por favor, use um dos navegadores listados abaixo e certifique-se de que as atualizações automáticas estão ativadas.",
		Japanese:   "サポートされたウェブブラウザーにアップグレードしてください。Campfireはモダンなウェブブラウザーが必要です。下記のブラウザーのいずれかを使用し、自動更新が有効になっていることを確認してください。",
	}
}

func (*ApplicationController) SignInPath() string { return paths.SignIn }

func (*ApplicationController) StylesPath() string { return "/" + paths.Styles }

func (*ApplicationController) PushPath() string { return paths.SubscriptionsPath }

// Attempts gives sign-in, verification, recovery and profile challenges separate
// counters so exhausting one cannot lock someone out of another.
func Attempts(scope string) web.RateLimit {
	return web.RateLimit{Scope: scope, Max: 10, Within: 3 * time.Minute}
}

// AllowAttempt counts an attempt from an action that must read the form first.
func (c *ApplicationController) AllowAttempt(ctx context.Context, scope string) (bool, error) {
	return Attempts(scope).Allow(ctx, c.Limits, web.RemoteIP(c.Request))
}

type Feedback struct{ Alert, Notice string }

func (c *ApplicationController) Feedback() Feedback {
	messages, _ := c.Alerts.Take(c, c.Request)
	return messages
}

func (c *ApplicationController) RedirectAlert(target, message string) (web.Response, error) {
	return c.Alerts.Redirect(c.Request, target, 302, Feedback{Alert: message}), nil
}

func (c *ApplicationController) RedirectNotice(target, message string) (web.Response, error) {
	return c.Alerts.Redirect(c.Request, target, 302, Feedback{Notice: message}), nil
}

func (c *ApplicationController) ReadAvatar(ctx context.Context, file *multipart.FileHeader, dst *[]byte, target string) (web.Response, error) {
	const invalid = "Avatar is too large or can't be read"
	if file == nil {
		return nil, nil
	}
	if file.Size > accounts.AvatarLimit {
		return c.RedirectAlert(target, invalid)
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	*dst, err = accounts.PrepareAvatar(ctx, data)
	if err != nil {
		return nil, err
	}
	if *dst == nil {
		return c.RedirectAlert(target, invalid)
	}
	return nil, nil
}

func (c *ApplicationController) TransferLink(ctx context.Context, target int64) (helpers.SharedLink, error) {
	token, err := accounts.TransferToken(ctx, c.DB, c.UserID, target)
	if err != nil {
		return helpers.SharedLink{}, err
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return helpers.SharedLink{
		ID: "session_transfer_url", Private: true, Recovery: target != c.UserID,
		URL: c.AbsoluteURL(paths.Transfer(token)), Label: "auto-login link",
		Title: "Your sign-in link", Text: "This private link signs you in to Campfire. Do not share it with anyone else.",
	}, nil
}

func (c *ApplicationController) Alert(context.Context) (string, error) {
	return c.Feedback().Alert, nil
}

func (c *ApplicationController) LastRoom(ctx context.Context) (int64, error) {
	var id int64
	if cookie, err := c.Request.Cookie("last_room"); err == nil {
		id, _ = strconv.ParseInt(cookie.Value, 10, 64)
	}
	return chat.LastRoom(ctx, c.DB, c.UserID, id)
}

func (c *ApplicationController) BackToRoom(ctx context.Context) (string, error) {
	return RoomPath(c.LastRoom(ctx))
}
