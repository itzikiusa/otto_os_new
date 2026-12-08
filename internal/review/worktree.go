package review

type PRWorktree struct {
	Path, Branch string
	ReviewRef    *string
}

func SHAMatches(full, head string) bool {
	full, head = trim(full), trim(head)
	return len(head) >= 7 && len(head) <= len(full) && asciiLower(full[:len(head)]) == asciiLower(head)
}
