# Security

BorsaX is a self-hosted server for gathering broker data in one place. The only broker login it uses today is Mubasher Trade, with credentials you supply.

Do not put any of these in a public issue or pull request:

- `MUBASHER_USERNAME` or `MUBASHER_PASSWORD`
- `ADMIN_PASSWORD` or an admin session token
- an API key, or a `?token=` value
- `SMTP_PASSWORD`, `RESEND_API_KEY`, or `DATABASE_URL`

Once this repository is on GitHub, report a vulnerability through private vulnerability reporting. Name the version, the route, and what you expected. Leave the secrets out.

The Docker Compose database password is the local default `borsax`. That port stays inside Compose. The API listens on `127.0.0.1`.
