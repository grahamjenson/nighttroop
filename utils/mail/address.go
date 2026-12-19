package mail

import "net/mail"

// maxAddressLength is the longest address an email standard allows
const maxAddressLength = 254

// Address is whether email is one email address, as it is typed, and no longer than an email standard allows
func Address(email string) bool {
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email && len(email) <= maxAddressLength
}
