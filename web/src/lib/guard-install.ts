// SPDX-License-Identifier: AGPL-3.0-or-later
// Imported first by main.tsx: ES modules run in import order, so the network
// guard is in place before the app can make a request.
import { installGuard } from './guard'

installGuard()
