# Student details on a drive

Each drive can carry one student's details. They sit outside the signed image, so the image is the same on every drive and "Check only" still proves that it is unchanged.

## The staff's list

A CSV file saved as "CSV UTF-8", with a heading row. [sample-students.csv](sample-students.csv) is an example with made-up people.

| Column | Rule |
|---|---|
| `student_id` | Required and different for every student. Letters, digits and `. _ / @ -`, up to 64 characters. |
| `name` | Required, so that staff can match a drive to a person. |
| `email` | Optional and different for every student. The address the student signs in with. |
| any other | Passed on under its own name: small letters, digits and `_`, up to 40 characters. |

At most 50 columns, and 1,000 characters for each value. One wrong row refuses the whole list, with its line number.

**No passwords or tokens.** Anyone who holds a drive can read what is on it, so the app refuses a list with a column such as `password`, `token`, `secret`, `otp` or `pin`. The student types the password in the exam, and the exam server checks it.

**Never commit a real list.** This repository is public. The app keeps the list in memory only and never sends it anywhere. Student numbers, not names, are saved in `drives.csv` on that computer.

## Matching drives to people

- The app gives each chosen drive the next student without a drive, in the order of the USB ports. You can type another number instead, for example for a replacement.
- After writing, the table shows port and student. Write the port names on your hub's slots once, and label each drive before you pull it out.
- If drives get mixed up, plug one in and use "Check only". It shows whose it is.
- With several computers, give each one its own part of the list. They do not know about each other.

## Format, for programs that read it

Raw bytes on the whole disk, not a file. All numbers are in bytes.

- Start: `floor(disk size / 4096) * 4096 - 1048576`. Reading 65,536 is always enough.
- Line 1: `EXAM-STUDENT 1`
- Line 2: length of the JSON, in decimal
- Line 3: SHA-256 of the JSON, in small hexadecimal letters
- Then the JSON (UTF-8, at most 60,000 bytes): one object whose values are all texts. Zeros follow.
- All zeros means that the drive has no student. The app always writes this area, so a used drive never keeps its former student.

[read_student.py](read_student.py) is a tested reader. [sample-block.bin](sample-block.bin) is the area of a drive for the first student in the sample list.

The checksum only finds damage. Anyone who holds a drive can change these details, so they say who the student claims to be. The exam server or the invigilator has to confirm it, and nothing here may change what the exam OS allows.
