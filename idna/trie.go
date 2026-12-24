// Copyright 2016 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package idna

// Don't use newIdnaTrie to avoid unconditional linking in of the table.
var trie = &idnaTrie{}
