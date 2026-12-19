package paths

const (
	Users             = "users"
	UsersPath         = "/" + Users
	Me                = Users + "/me"
	Sidebar           = "sidebar"
	Subscriptions     = "push_subscriptions"
	SubscriptionsPath = "/" + Me + "/" + Subscriptions
	Avatar            = "avatar"
)

// AvatarPath accepts a URL-safe signed token, "me" or the route wildcard.
func AvatarPath(token string) string { return UsersPath + "/" + token + "/" + Avatar }

const Profile = "profile"
const ProfilePath = "/" + Me + "/" + Profile
