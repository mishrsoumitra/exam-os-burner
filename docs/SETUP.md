# Setting up

You do this once. It needs a Google Workspace administrator and someone who can create resources in your AWS account.

**This repository is public. Never commit `config.json`, the signing key, or the list of people.** `.gitignore` already leaves out the first two.

## 1. Google

1. In the [Google Cloud console](https://console.cloud.google.com/), create a project inside your organization.
2. Set the audience of the app to **Internal**. Then only accounts of your Workspace can sign in.
3. Create an OAuth client of type **Desktop app**. Note its client ID and client secret. Google [does not treat a desktop app's secret as confidential](https://developers.google.com/identity/protocols/oauth2/native-app), but keep it out of this repository anyway.

Require 2-Step Verification for these people in the Workspace admin console. The app cannot check that.

## 2. AWS

AWS [supports Google sign-in directly](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_roles_create_for-idp_oidc.html), so no identity provider has to be created.

```
aws cloudformation deploy --template-file aws/template.yaml --stack-name exam-burner \
  --capabilities CAPABILITY_IAM \
  --parameter-overrides GoogleClientId=CLIENT_ID AllowedAccountNumbers=0
aws cloudformation describe-stacks --stack-name exam-burner --query 'Stacks[0].Outputs'
```

This creates a private bucket and one role that can only read the image. `0` means that nobody is allowed yet.

## 3. Signing key

On a computer you trust, not in AWS:

```
go run ./cmd/exam-release keygen -key exam-signing.key
```

It asks for a passphrase and prints the public key. Keep the file and a backup offline. Whoever has both the file and the passphrase can approve an image. If you lose them, make a new key and give everyone a new build of the app.

## 4. Build the app

Copy `internal/config/config.example.json` to `internal/config/config.json` and fill it in:

| Setting | Value |
|---|---|
| `google_client_id`, `google_client_secret` | from step 1 |
| `google_workspace_domain` | your domain, for example `example.org` |
| `aws_region`, `aws_role_arn`, `aws_bucket` | the outputs of step 2 |
| `trusted_keys` | a list with the public key from step 3 |

Then run `./build.sh` (needs [Go](https://go.dev/dl/)) and hand out the files in `dist/`. The settings are inside the app, so nobody can point a copy at another storage.

To change keys without a gap, list both the old and the new public key, give everyone that build, and only then sign with the new key.

## 5. Allow people

Each person opens the app and signs in. The app refuses and shows their Google account number. Check with the person that the number is theirs, then run the `deploy` command of step 2 again with all numbers:

```
AllowedAccountNumbers=111111111111111111111,222222222222222222222
```

Account numbers are used because Google and AWS both advise against email addresses, which can change hands. AWS limits this list's length: about 60 people fit in the standard limit.

## 6. Publish an image

```
go run ./cmd/exam-release sign -key exam-signing.key -image exam-os.iso -release 1 -version 2027.01
```

It writes `latest.json` and prints the two upload commands. Raise `-release` every time. An image stops being accepted after 60 days unless you set `-days`.

Sign only an image that you built and tested yourself. The signature says "we approve this", not "this is safe".

## Who downloaded what

Turn on [CloudTrail data events](https://docs.aws.amazon.com/AmazonS3/latest/userguide/cloudtrail-logging-s3-info.html) for the bucket to record each download. The sign-in records there include the Google account number.
