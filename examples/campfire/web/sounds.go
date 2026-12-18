package web

import (
	"maps"
	"slices"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
)

var soundNames = strings.Join(slices.Sorted(maps.Keys(sounds)), " ")

func (ApplicationHelper) SoundNames() string { return soundNames }

// A sound is the presentation of a built-in /play command. The original
// message remains the source for editing, search and delivery to bots.
type sound struct {
	Name, Text, Image string
	Width, Height     int
}

func (ApplicationHelper) Sound(p chat.Post) sound {
	if p.Filename != "" {
		return sound{}
	}
	name, ok := strings.CutPrefix(p.Body.Text, "/play ")
	if !ok {
		return sound{}
	}
	return sounds[name]
}

// Once Campfire app/models/sound.rb, 8a58768a38d3. See ../MIT-LICENSE.
var sounds = map[string]sound{
	"56k":           {Name: "56k", Image: "56k.webp", Width: 79, Height: 33},
	"ballmer":       {Name: "ballmer", Text: "developers!"},
	"bell":          {Name: "bell", Text: "🔔"},
	"bezos":         {Name: "bezos", Text: "😆💭"},
	"bueller":       {Name: "bueller", Text: "anyone?"},
	"butts":         {Name: "butts", Text: "👐 🚬"},
	"clowntown":     {Name: "clowntown", Image: "clowntown.webp", Width: 210, Height: 150},
	"cottoneyejoe":  {Name: "cottoneyejoe", Text: "🎶🙉🎶 "},
	"crickets":      {Name: "crickets", Text: "hears crickets chirping"},
	"curb":          {Name: "curb", Image: "curb.webp", Width: 150, Height: 101},
	"dadgummit":     {Name: "dadgummit", Text: "dad gummit!! 🎣"},
	"dangerzone":    {Name: "dangerzone", Image: "dangerzone.webp", Width: 157, Height: 32},
	"danielsan":     {Name: "danielsan", Text: "🎆 🏆 🎆"},
	"deeper":        {Name: "deeper", Image: "top.webp", Width: 188, Height: 80},
	"donotwant":     {Name: "donotwant", Image: "donotwant.webp", Width: 150, Height: 150},
	"drama":         {Name: "drama", Image: "drama.webp", Width: 300, Height: 16},
	"flawless":      {Name: "flawless", Text: "#flawless"},
	"glados":        {Name: "glados", Text: "🤖💢"},
	"gogogo":        {Name: "gogogo", Text: "Go, go, go!"},
	"greatjob":      {Name: "greatjob", Image: "greatjob.webp", Width: 79, Height: 16},
	"greyjoy":       {Name: "greyjoy", Text: "😖🎺"},
	"guarantee":     {Name: "guarantee", Text: "guarantees it 👌"},
	"heygirl":       {Name: "heygirl", Text: "✨💁✨"},
	"honk":          {Name: "honk", Text: "HONK"},
	"horn":          {Name: "horn", Text: "🐶 ✂️ 🐱"},
	"horror":        {Name: "horror", Text: "💀 💀 💀 💀 💀 💀 💀"},
	"inconceivable": {Name: "inconceivable", Text: "doesn't think it means what you think it means…"},
	"letitgo":       {Name: "letitgo", Text: "❄️👩❄️⛄️❄️"},
	"live":          {Name: "live", Text: "is DOING IT LIVE"},
	"loggins":       {Name: "loggins", Image: "loggins.webp", Width: 200, Height: 151},
	"makeitso":      {Name: "makeitso", Text: "make it so 👉"},
	"noooo":         {Name: "noooo", Text: "👸💀😒"},
	"nyan":          {Name: "nyan", Image: "nyan.webp", Width: 36, Height: 15},
	"ohmy":          {Name: "ohmy", Text: "raises an eyebrow 😏"},
	"ohyeah":        {Name: "ohyeah", Text: "isn't playing by the rules"},
	"pushit":        {Name: "pushit", Image: "pushit.webp", Width: 104, Height: 15},
	"rimshot":       {Name: "rimshot", Text: "plays a rimshot"},
	"rollout":       {Name: "rollout", Text: "is rolling out 🚗"},
	"rumble":        {Name: "rumble", Image: "rumble.webp", Width: 220, Height: 150},
	"sax":           {Name: "sax", Text: "🌇🎷🎶"},
	"secret":        {Name: "secret", Text: "found a secret area 🔑"},
	"sexyback":      {Name: "sexyback", Text: "🔞"},
	"story":         {Name: "story", Text: "and now you know…"},
	"tada":          {Name: "tada", Text: "plays a fanfare 🎏"},
	"tmyk":          {Name: "tmyk", Text: "✨ ⭐️ The More You Know ✨ ⭐️"},
	"totes":         {Name: "totes", Text: "😁👍"},
	"trololo":       {Name: "trololo", Text: "трололо"},
	"trombone":      {Name: "trombone", Text: "plays a sad trombone"},
	"unix":          {Name: "unix", Text: "knows this 💻"},
	"vuvuzela":      {Name: "vuvuzela", Text: "======<() ~ ♪ ~♫"},
	"what":          {Name: "what", Image: "what.webp", Width: 100, Height: 131},
	"whoomp":        {Name: "whoomp", Text: "👏‼️😎"},
	"wups":          {Name: "wups", Text: "wups!"},
	"yay":           {Name: "yay", Image: "yay.webp", Width: 103, Height: 50},
	"yeah":          {Name: "yeah", Image: "yeah.webp", Width: 104, Height: 15},
	"yodel":         {Name: "yodel", Text: "📣🗻🙉"},
}
