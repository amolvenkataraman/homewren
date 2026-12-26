#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Make a self-signed certificate for running homewren with TLS on localhost:
#   tools/dev-cert.sh && HOMEWREN_TLS_CERT=cert.pem HOMEWREN_TLS_KEY=key.pem go run ./cmd/homewren
set -e
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
  -keyout key.pem -out cert.pem -days 30 -subj /CN=localhost \
  -addext subjectAltName=DNS:localhost,IP:127.0.0.1
echo "wrote cert.pem and key.pem (valid 30 days, localhost only)"
