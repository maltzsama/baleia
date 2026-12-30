package catalogs

import "fmt"

// AlreadyRegisteredError refuses a change that would register a Polaris
// catalog a second time. Existing is the catalog that already registers it.
type AlreadyRegisteredError struct{ Existing string }

func (e *AlreadyRegisteredError) Error() string {
	return fmt.Sprintf("this Polaris catalog is already registered as %q", e.Existing)
}
