package boot

import "os"

// MailKey controls both account links and their delivery jobs.
func MailKey() string {
	if os.Getenv("SMTP_ENABLED") == "false" {
		return ""
	}
	return os.Getenv("RESET_KEY")
}
