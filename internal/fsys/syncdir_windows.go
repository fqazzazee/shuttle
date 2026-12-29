// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package fsys

import "os"

// syncDir does nothing: Windows has no way to flush one folder. NTFS keeps
// names in its own journal.
func syncDir(*os.Root, string) error { return nil }
