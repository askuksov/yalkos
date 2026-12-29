# Two-factor authentication

With two-factor authentication on, sign-in asks for your password and then for a code from an authenticator app (any app that supports time-based one-time passwords). It is optional for each user until the Owner requires it. API keys are not affected.

The server needs a [secret key](#the-secret-key) before anyone can use it.

## Turning it on

1. Open **Settings → Security** and press **Turn on**.
2. Enter your password and press **Continue**.
3. Scan the QR code with your authenticator app, or type the **Manual key** into it.
4. Enter the code the app shows and press **Confirm**.
5. Save the 10 recovery codes (**Copy** or **Download**). They are shown only once. Check **I saved these codes** and press **Done**.

Turning it on signs you out everywhere else.

## Signing in

After your email and password, enter the code from your authenticator app and press **Verify**. Without the app, choose **Use a recovery code** and enter one of your recovery codes; each works once. If few are left after that, the app takes you to **Settings → Security** to make new ones.

A code from the app is accepted only once: if you have just used one, wait for the next. After 5 wrong codes, or 5 minutes, start again with your password. Too many wrong codes or passwords block further attempts for a while.

Resetting a forgotten password by email asks for a code as well.

## Recovery codes

**Settings → Security** shows how many recovery codes are left. To get a new set, press **Regenerate recovery codes**, enter a code from your authenticator app (a recovery code does not work here) and press **Regenerate**. The old codes stop working.

## Replacing the authenticator

Use this for a new phone, or after losing the old one.

1. Under **Settings → Security**, press **Replace authenticator**.
2. Enter your password and a code from the old authenticator, or a recovery code if you no longer have it, and press **Continue**.
3. Add the new QR code or key to the new authenticator, enter its code and press **Confirm**.
4. Save the new recovery codes.

The old authenticator keeps working until the new one is confirmed. After that it no longer works, the old recovery codes are gone and you are signed out everywhere else.

With a lost phone, a recovery code signs you in and a second one starts the replacement.

## Turning it off

Under **Settings → Security**, press **Turn off**, enter your password and a code from the app or a recovery code, and press **Turn off two-factor authentication**. This is not possible while the workspace requires two-factor authentication.

## Requiring it for everyone

The Owner can switch on **Require two-factor authentication for everyone** on the **Members** page. The switch is available once the server has a secret key and the Owner's own two-factor authentication is on. Before it takes effect, a confirmation says how many members do not have it yet.

Those members stay signed in, but all they can do is set it up or sign out. New members set it up right after joining. Nobody can turn their own two-factor authentication off while it is required. The Owner can switch the requirement off again with the same switch. Owners and Admins see on the **Members** page who has it on.

## Security emails

When [email](install.md#email) is configured, you get an email when:

- two-factor authentication is turned on or off;
- the authenticator is replaced;
- new recovery codes are created;
- a recovery code is used to sign in (with the time and the address);
- the server operator resets your two-factor authentication.

## For administrators

### The secret key

Authenticator secrets are stored encrypted with a key that is not in the database. `SECRET_KEY_FILE` is the path of a file holding it: 32 random bytes, base64.

```sh
openssl rand -base64 32 > secret.key
chmod 600 secret.key
```

With Docker Compose the file also has to be mounted into the container and, on Linux with Docker Engine, owned by the app's user; follow [Installing → Secret key](install.md#secret-key).

Back the key up, separately from the database dumps. A dump together with the key defeats the protection; without the key, every user's two-factor authentication must be reset.

### Reset from the server

For a user who has lost both the authenticator and the recovery codes, run in the directory with `docker-compose.yml`:

```sh
docker compose run --rm app user reset-2fa --email you@example.com
```

The command turns that user's two-factor authentication off and ends their sessions. If the workspace requires it, they set it up again after signing in. For a user who has it neither on nor being set up, the command says so and changes nothing.

```sh
docker compose run --rm app user reset-2fa --all
```

`--all` does the same for everyone who has it on or was setting it up. It lists them and asks you to type `yes` (`type "yes" to continue:`); add `--yes` to skip the question.

The command works directly on the database, needs no secret key and does not need a running server. Without Docker it is `bin/yalkos user reset-2fa --email <email> | --all [--yes]`.

### If the key is lost or wrong

The server refuses to start rather than run without being able to check codes. The log shows one of these messages:

```
two-factor authentication is in use but SECRET_KEY_FILE is not set; put the right key back (SECRET_KEY_FILE), or create a new key and run `yalkos user reset-2fa --all`
```

```
SECRET_KEY_FILE does not match the key 2FA secrets were encrypted with; put the right key back (SECRET_KEY_FILE), or create a new key and run `yalkos user reset-2fa --all`
```

"In use" means that someone has two-factor authentication on or the workspace requires it.

A key file that cannot be read or does not hold a key stops the start too:

```
SECRET_KEY_FILE: open /run/secrets/secret_key: permission denied
```

The app's user cannot read the file: fix its owner and mode as described in [Installing → Secret key](install.md#secret-key).

```
SECRET_KEY_FILE: the key must be 32 bytes, base64
```

The file holds something else than one key of 32 bytes in base64.

When the workspace requires two-factor authentication, the server needs a key to start, and `reset-2fa --all` does not turn the requirement off: put the key back, or create a new one and then run `reset-2fa --all`.

Put the right key back if you have it. If it is lost, replace it and reset everyone, in the directory with `docker-compose.yml`. The app stays stopped until the reset is done: with a new key it refuses to start before that, and with the old one somebody could turn two-factor authentication on while you reset.

1. Stop the app:

   ```sh
   docker compose stop app
   ```

2. Remove the old key and create a new one:

   ```sh
   rm secret.key
   openssl rand -base64 32 > secret.key
   chmod 600 secret.key
   ```

   On Linux with Docker Engine, also give the file to the app's user (on macOS skip this, as in [Installing → Secret key](install.md#secret-key)):

   ```sh
   sudo chown 65532:65532 secret.key
   ```

   The `secrets:` entry and `YALKOS_SECRET_KEY_FILE` stay as they are.

3. Reset everyone:

   ```sh
   docker compose run --rm app user reset-2fa --all
   ```

4. Recreate the app, so it reads the new key:

   ```sh
   docker compose up -d --force-recreate --wait app
   ```
