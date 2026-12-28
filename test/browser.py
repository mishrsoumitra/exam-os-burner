"""Clicks through the demo in Chrome. usage: browser.py DEMO_PROGRAM [SCREENSHOT_FOLDER]"""
import os
import pathlib
import subprocess
import sys
import time

from playwright.sync_api import expect, sync_playwright

shots = pathlib.Path(sys.argv[2]) if len(sys.argv) > 2 else None
app = subprocess.Popen([sys.argv[1]], stdout=subprocess.PIPE, text=True, env={**os.environ, "EXAM_BURNER_NO_BROWSER": "1"})
app.stdout.readline()
url = app.stdout.readline().strip()
try:
    with sync_playwright() as p:
        browser = p.chromium.launch(channel="chrome", args=["--no-sandbox"])
        page = browser.new_page(viewport={"width": 1100, "height": 760})
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))

        def shot(name):
            if shots:
                shots.mkdir(exist_ok=True)
                page.screenshot(path=shots / f"{name}.png")

        def button(name):
            return page.get_by_role("button", name=name)

        page.goto(url)
        button("Sign in with Google").click()
        page.get_by_text("ravi@example.org").click()
        expect(page.get_by_role("alert")).to_contain_text("not on the list")
        shot("refused")
        button("Sign in with Google").click()
        page.get_by_text("asha@example.org").click()
        expect(page.get_by_text("its signature is good")).to_be_visible(timeout=30000)
        expect(button("Write drives")).to_be_disabled()
        files = pathlib.Path(__file__).resolve().parent.parent / "docs"
        page.locator("#file").set_input_files({"name": "bad.csv", "mimeType": "text/csv", "buffer": b"student_id,name\nA,x\nA,y\n"})
        expect(page.get_by_role("alert")).to_contain_text("line 3: student A is already on line 2")
        page.locator("#file").set_input_files(files / "sample-students.csv")
        expect(page.get_by_text("5 students, 0 have a drive")).to_be_visible()
        page.get_by_label("Choose all drives").check()
        numbers = page.get_by_label("Student number")
        expect(numbers).to_have_count(4)
        numbers.nth(2).fill("S-0005")
        time.sleep(2)  # the page refreshes meanwhile and must keep what was typed
        expect(numbers.nth(2)).to_have_value("S-0005")
        expect(page.get_by_text("Fifth Example")).to_be_visible()
        shot("students")
        button("Write 4 drives").click()
        expect(button("Erase and write")).to_be_disabled()
        page.locator("#typed").fill("3")
        expect(button("Erase and write")).to_be_disabled()
        page.locator("#typed").fill("4")
        expect(page.locator("#asklist")).to_contain_text("for Example Student (S-0001)")
        shot("confirm")
        button("Erase and write").click()
        expect(page.get_by_text("Writing", exact=True).first).to_be_visible()
        shot("writing")
        expect(page.get_by_text("Written and checked")).to_have_count(3, timeout=60000)
        expect(page.get_by_text("too small")).to_be_visible()
        expect(button("Write drives")).to_be_disabled()  # nothing stays chosen
        expect(page.get_by_text("5 students, 3 have a drive")).to_be_visible()
        shot("done")
        page.get_by_label("Choose Pretend drive 1").check()
        button("Check only").click()
        expect(page.get_by_text("Matches the image")).to_be_visible(timeout=30000)
        expect(page.get_by_role("cell", name="Example Student S-0001")).to_be_visible()
        page.get_by_label("Choose Pretend drive 2").check()
        expect(numbers).to_have_value("S-0003")  # the next student without a drive
        button("Quit").click()
        expect(page.get_by_text("Exam Burner is closed")).to_be_visible()
        assert not errors, errors
        browser.close()
    assert app.wait(10) == 0
finally:
    app.kill()
print("The demo works in the browser.")
