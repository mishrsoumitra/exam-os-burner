# Exam Burner

An app that lets listed people download the exam OS image from your private AWS storage and write it to one or more USB drives. It works out by itself whether the image is genuine and whether each drive was written correctly.

**Status:** first version. The writing code is tested on virtual disks for Linux, macOS and Windows. It has **not** been used with a real USB drive, a real Google sign-in or a real AWS account yet.

## Try the demo

The demo runs everything on your own computer. Its drives are pretend files, and that build contains no code that can open a real drive.

```
go run -tags demo ./cmd/exam-burner
```

## Use it

1. Set up Google, AWS and the signing key once: [docs/SETUP.md](docs/SETUP.md).
2. Open the app and sign in with your work Google account. It downloads the current image and checks it.
3. If each drive belongs to one student, load the student list: [docs/STUDENT-DATA.md](docs/STUDENT-DATA.md).
4. Plug in USB drives, choose them, type the number of drives to confirm, and allow administrator access.
5. Wait for "Written and checked". Anything else means that the drive must not be used.

"Check only" compares drives with the current image without changing them. Windows may add its own files to a drive that is plugged in, so a used drive can differ without any bad intent.

## What protects the image

The code is public, so nothing here depends on it being secret.

| Risk | What stops it |
|---|---|
| Someone outside your list wants the image | AWS checks the Google sign-in and gives one hour of read access, only to listed account numbers. The app holds no AWS keys. |
| The storage or an AWS account is taken over and the image is replaced | The image must match a description signed with your key (Ed25519). The key never goes to AWS. |
| An old signed image is offered again | Each release has a number and an expiry date. The app refuses a lower number than it has seen on that computer. |
| The file changes on the computer after the check | The part that writes checks the signature and the SHA-256 again, over the same bytes that it writes. |
| A drive is faulty or claims more space than it has | Everything is read back from the drive, past the system's cache, and compared. |
| A drive is pulled out or writing stops | The part that makes a drive start a PC is written last, so an unfinished drive does not start. |
| The wrong disk is erased | Only USB disks up to 260 GB that the system does not run from are offered. A drive that was swapped after you chose it is refused. |
| A web site tries to control the app | The app's page answers only on this computer, only under its own address, and only with a one-time secret. |

What it does **not** protect against:

- A person on your list can copy the image, and anyone who holds a drive can read what is on it, including the Wi-Fi password and the student's details.
- The student's details on a drive can be changed by whoever holds it. The exam server or the invigilator has to confirm who someone is.
- Someone who controls the computer that writes the drives can get around the app. Use computers you trust.
- Removing a person from the list stops their next sign-in. Access they already have lasts up to one hour, and copies they already made stay with them.
- A finished drive can be changed later on another computer. "Check only" finds changes to the image, but not a changed student.

The image is deleted from the computer when you sign out or quit. Results, with student numbers, are kept in `drives.csv`; the app shows where.

## Tests

```
go test ./... && go test -race -tags demo ./...
sudo test/vm.sh IMAGE WORKDIR    # virtual machine with emulated USB drives
```

GitHub runs these for every pull request, and also writes to an attached virtual disk on macOS and Windows.

## Known limits

- The app is not signed with an Apple or Microsoft certificate yet, so macOS and Windows warn before opening it.
- macOS may ask to allow access to removable volumes, and may refuse until Full Disk Access is on. This needs a test on a real Mac.
- On Windows, a drive must be ejected by hand after writing.
- The app opens in the web browser, not in its own window.
