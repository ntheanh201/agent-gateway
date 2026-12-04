#!/usr/bin/env bash
# Adds a Dex login and prints its generated password once. Usage: ./add-user.sh jane.doe@example.org [username]
set -euo pipefail
cd "$(dirname "$0")"
email=${1:?usage: ./add-user.sh <email> [username]}
user=${2:-${email%@*}}
[[ "$email" =~ ^[^@[:space:]]+@[^@[:space:]]+$ ]] || { echo "not an email: $email" >&2; exit 1; }
grep -qiF "email: \"$email\"" dex.yaml && { echo "$email already exists" >&2; exit 1; }
pass=$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-16)
if command -v htpasswd >/dev/null; then
  hash=$(htpasswd -nbBC 10 x "$pass" | cut -d: -f2-)
else
  hash=$(docker run --rm httpd:2.4-alpine htpasswd -nbBC 10 x "$pass" | cut -d: -f2-)
fi
id=$(cat /proc/sys/kernel/random/uuid 2>/dev/null || uuidgen | tr 'A-Z' 'a-z')
cat >> dex.yaml <<U
  - email: "$email"
    username: "$user"
    userID: "$id"
    hash: "$hash"
U
docker compose restart dex >/dev/null 2>&1
echo "$email  password: $pass"
echo "Send it privately. To reset a password: ./remove-user.sh <email> && ./add-user.sh <email>."
