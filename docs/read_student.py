"""Reads the student details from an exam drive. usage: read_student.py DISK"""
import hashlib
import json
import os
import sys


def read_student(path):
    """Returns a dict of texts, or None when the drive has no student."""
    with open(path, "rb") as disk:
        size = disk.seek(0, os.SEEK_END)
        disk.seek(size // 4096 * 4096 - 1048576)
        block = disk.read(65536)
    if not block.strip(b"\0"):
        return None
    parts = block.split(b"\n", 3)
    if len(parts) != 4 or parts[0] != b"EXAM-STUDENT 1" or not parts[1].isdigit() or not 0 < int(parts[1]) <= 60000:
        raise ValueError("not a student block")
    text = parts[3][:int(parts[1])]
    if hashlib.sha256(text).hexdigest().encode() != parts[2]:
        raise ValueError("the student block is damaged")
    student = json.loads(text)
    if not isinstance(student, dict) or not all(isinstance(v, str) for v in student.values()):
        raise ValueError("not a flat list of texts")
    if not student.get("student_id") or not student.get("name"):
        raise ValueError("student_id or name is missing")
    return student


if __name__ == "__main__":
    sys.stdout.buffer.write(json.dumps(read_student(sys.argv[1]), ensure_ascii=False).encode() + b"\n")
