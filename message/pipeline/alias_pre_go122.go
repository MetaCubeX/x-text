// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !go1.22

package pipeline

import "go/types"

// Before Go 1.22, go/types always resolves aliases.
func unalias(t types.Type) types.Type { return t }
