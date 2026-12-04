# Sign in

This page shows each way to sign in to a site and to control, and what ends a sign in.
[request_path.md](request_path.md#site) shows how a signed in request is examined.

## Site

The routes are on the address of the site, `<site>.<HOST_NAME>`. Only the roles admin, user and clinician sign in to
the pages (`utils/can/login.go` `IdentityLoginToWebsite`).

```mermaid
stateDiagram-v2
  state "Signed out" as out
  state "Password correct" as password
  state "Pre-auth cookie, 5 minutes" as preauth
  state "Passkey session cookie" as ceremony
  state "Credentials shown one time" as welcome
  state "Signed in, JWT cookie, 1 hour" as signedIn
  state "Printable report only, no cookie" as report

  [*] --> out
  out --> password: POST /login
  password --> signedIn: TOTP not necessary
  password --> preauth: TOTP necessary
  preauth --> signedIn: POST /login/totp
  out --> ceremony: POST /login/passkey/begin
  ceremony --> signedIn: POST /login/passkey/finish
  out --> welcome: new site, or backup key on the public site
  welcome --> signedIn: POST /welcome/passkey/begin, then finish
  welcome --> out: no passkey added
  out --> signedIn: GET /login/assume, link from control
  out --> report: GET /report, clinician link
  signedIn --> out: sign out, expiry, or identity revoked
```

| State or step | File and function | Limits spent |
| ------------- | ----------------- | ------------ |
| `POST /login` | `server/siteapi/sitelogin/login.go` `POSTLogin`, `loginTheUserPasswordOnly` | `login_ip`, and `login_name` of the username |
| `TOTP necessary` | `utils/can/login.go` `IdentityMustLoginWithTotp`: an admin, or an identity with a TOTP secret | |
| `Pre-auth cookie` | `utils/security/cookies.go` `SetUserPreAuthCookie`, `utils/security/jwt.go` `GeneratePreAuthJWTToken` | |
| `POST /login/totp` | `server/siteapi/sitelogin/login.go` `POSTLoginTOTP`, `validateIdentityTOTP` | `login_ip`, and `login_name` of the username in the cookie |
| `POST /login/passkey/begin` | `server/siteapi/sitelogin/passkey.go` `POSTPasskeyLoginBegin`, `PasskeyBegin` | |
| `POST /login/passkey/finish` | `server/siteapi/sitelogin/passkey.go` `POSTPasskeyLoginFinish`, `passkeySignIn` | `login_ip`, and `login_name` of `passkey` |
| `Credentials shown one time` | `server/publicapi/welcome.go` `welcomeURL`, `POSTWelcomeHandler` | |
| `backup key on the public site` | `server/publicapi/recover.go` `POSTRecoverSiteHandler`, `data/db/site_recovery.go` `RecoverSiteAdmin` | `login_ip`, and `login_name` of `:backup_key` |
| `POST /welcome/passkey/begin, then finish` | `server/siteapi/sitelogin/passkey.go` `POSTWelcomePasskeyBegin`, `POSTWelcomePasskeyFinish`, `welcomeAdmin` | |
| `GET /login/assume` | `server/siteapi/sitelogin/assume.go` `GETAssume`, `utils/security/assume.go` `VerifyAssumeJWTToken`; the link comes from `server/controlapi/controlcollections/sites.go` `AssumeHandler` | |
| `GET /report` | `server/siteapi/sitecollections/report_link.go` `ReportLinkHandler`, `utils/security/report_link.go` `VerifyReportJWTToken`; the link comes from `utils/httputils/report_link.go` `ReportLink` | |
| `Signed in` | `server/siteapi/sitelogin/login.go` `signIn`, `utils/security/jwt.go` `GenerateUserJWTToken` | |
| `sign out, expiry, or identity revoked` | `server/siteapi/sitelogin/login.go` `POSTLogoutHandler`, `utils/httputils/context_site.go` `GetJWTSiteIdentity`, `CheckIssuedAfterCredentialsChanged` | |

All the routes above on the address of the site also spend `site_unauth` (see [request_path.md](request_path.md#limits)). The `POST` routes to
sign in, to add the welcome passkey and to recover go through `AllowedCountriesMiddleware`.

What ends a sign in:

- `POST /logout` removes the cookie.
- The JWT stops after 1 hour. No request makes it longer.
- The password or the TOTP secret of the identity changes after the JWT was made.
- The identity is disabled or deleted, or its role changes.
- An event stream and a Socket.IO connection stop when their identity is revoked (`IdentityRevoked`).

Other rules:

- An API client sends `name`, `password` and `totp` in one `POST /login` with JSON. The answer is the JWT, not a cookie
  (`PostLoginFromAPI`).
- The credentials of a new or recovered site stay in memory for 10 minutes, and are shown one time
  (`server/publicapi/welcome.go`).
- The welcome passkey is possible for 15 minutes after the credentials are shown, and only if the admin has no
  passkey.
- A site also has `POST /recover` with JSON. It gives the new credentials in its answer, and does not sign in
  (`server/siteapi/sitelogin/recover.go` `POSTRecover`). It spends the same limits as the public route.
- A link from control is good for 1 minute and for one use.
- A clinician link does not stop by time. It stops when the credentials of the clinician change, or the clinician is
  disabled or deleted.
- A Nightscout app does not sign in here. It sends its token to the Nightscout API
  (`server/nightscoutapi/middleware.go` `NightscoutAuthMiddleware`).

## Control

The routes are on `control.<HOST_NAME>`.

```mermaid
stateDiagram-v2
  state "Signed out" as out
  state "Passkey session cookie" as ceremony
  state "Recover link sent by email" as link
  state "New password shown one time" as newPassword
  state "Signed in, JWT cookie, 1 hour" as signedIn

  [*] --> out
  out --> signedIn: POST /login with password and TOTP
  out --> ceremony: POST /login/passkey/begin
  ceremony --> signedIn: POST /login/passkey/finish
  out --> link: POST /login/recover
  link --> newPassword: POST /login/recover/password
  newPassword --> out: sign in with the new password and TOTP
  signedIn --> out: sign out, expiry, or credentials changed
```

| State or step | File and function | Limits spent |
| ------------- | ----------------- | ------------ |
| `POST /login with password and TOTP` | `server/controlapi/login.go` `POSTLogin`, `loginTheControlUser` | `login_ip`, and `login_name` of the username |
| `POST /login/passkey/begin` | `server/controlapi/passkey.go` `POSTPasskeyLoginBegin` | |
| `POST /login/passkey/finish` | `server/controlapi/passkey.go` `POSTPasskeyLoginFinish` | `login_ip`, and `login_name` of `passkey` |
| `POST /login/recover` | `server/controlapi/recover.go` `POSTRecover`, `verifiedAdmin` | `login_ip`, and `login_name` of the email address |
| `POST /login/recover/password` | `server/controlapi/recover.go` `POSTNewPassword` | |
| `Signed in` | `utils/security/jwt.go` `GenerateControlJWTToken`, `utils/security/cookies.go` `SetControlLoginCookie` | |
| `sign out, expiry, or credentials changed` | `server/controlapi/login.go` `POSTLogoutHandler`, `server/controlapi/middleware.go` `tryLoginWithJWTToken` | |

- Control has no pre-auth step. One `POST /login` has the username, the password and the TOTP code.
- A recover link is sent only if the server sends email, and only to a verified email address of an admin.
- A recover link is good for 1 hour and for one use. An admin gets one link each hour.
- A new password from a recover link removes the passkeys of the admin. The TOTP secret does not change.
- A sign in also stops when the role of the admin changes, or the admin is deleted.
- The control limits use the same limiters as a site, with the name of the control site in place of a site
  (`utils/httputils/rates.go` `ControlLoginAttemptsWithinRateLimit`).
- Before the setup is done, each try of the setup code spends `login_ip`, and `login_name` of `:setup`
  (`server/controlapi/setup.go` `setupWithinRateLimit`).
