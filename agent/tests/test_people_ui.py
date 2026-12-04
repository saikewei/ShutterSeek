"""Desktop and touch coverage of the people UI with an isolated API fixture."""
import base64
import json
import mimetypes
from pathlib import Path
import unittest
from urllib.parse import parse_qs, urlparse

from playwright.async_api import async_playwright

DIST = Path(__file__).resolve().parents[2] / "frontend" / "dist"
PIXEL = base64.b64decode("UklGRiQAAABXRUJQVlA4TBcAAAAvP8APAAdQmMIUpv8BICH8f69F9D/1AwA=")
BOX = {"id": 11, "photo_id": 2, "x": .2, "y": .3, "w": .35, "h": .35, "person_id": 0, "name": ""}


@unittest.skipUnless((DIST / "index.html").exists(), "build frontend first")
class PeopleUITest(unittest.IsolatedAsyncioTestCase):
    async def run_review(self, mobile):
        async with async_playwright() as playwright:
            browser = await playwright.chromium.launch(args=["--disable-dev-shm-usage"])
            ctx = await browser.new_context(viewport={"width": 390, "height": 844} if mobile else {"width": 1440, "height": 900},
                                            is_mobile=mobile, has_touch=mobile)
            page = await ctx.new_page()
            page.set_default_timeout(8000)
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            state = "scanning"
            edit = None
            async def fixture(route):
                nonlocal state, edit
                req = route.request
                url = urlparse(req.url)
                path, query = url.path, parse_qs(url.query)
                if path.endswith(".webp") or "/crops/" in path:
                    await route.fulfill(content_type="image/webp", body=PIXEL)
                    return
                if not path.startswith("/api/"):
                    file = DIST / (path.lstrip("/") or "index.html")
                    if file.is_file():
                        await route.fulfill(content_type=mimetypes.guess_type(file)[0] or "application/octet-stream", body=file.read_bytes())
                    else:
                        await route.abort()
                    return
                if path.endswith("/auth/me"):
                    payload = {"id": 42, "username": "tester", "role": "admin"}
                elif path.endswith("/capabilities"):
                    payload = {"enabled": "/faces/" in path}
                elif path.endswith("/status"):
                    payload = {"online": True, "public_total": 21058, "run": {
                        "id": 3, "status": state, "resume_status": "scanning", "total": 21058,
                        "done": 100, "detected": 120, "seconds": 50, "failures": 0,
                    }}
                elif path.endswith("/control"):
                    state = "paused" if req.post_data_json["action"] == "pause" else "scanning"
                    payload = {}
                elif path.endswith("/cards"):
                    if query.get("kind") == ["groups"]:
                        payload = {"run": 3, "items": [] if edit else [{"id": 11, "cover": 11, "count": 3}]}
                    else:
                        payload = {"run": 0, "items": [{"id": 18, "name": "外婆", "cover": 11, "count": 1}] if edit else []}
                elif path.endswith("/boxes"):
                    payload = [] if edit and query.get("kind") == ["group"] else [BOX]
                elif path.endswith("/review"):
                    edit = req.post_data_json
                    payload = {"edit_id": 51}
                elif path.endswith("/undo/51"):
                    edit = None
                    payload = {}
                elif path.endswith("/albums"):
                    payload = {"items": []}
                else:
                    payload = {}
                await route.fulfill(content_type="application/json", body=json.dumps(payload))

            async def press(locator):
                if mobile:
                    await locator.tap()
                else:
                    await locator.click()

            await page.route("http://people-ui.test/**", fixture)
            await page.goto("http://people-ui.test/#/admin/people?tab=scan")
            await page.get_by_text("检测与提取特征", exact=True).wait_for()
            await press(page.get_by_role("button", name="暂停", exact=True))
            await page.get_by_text("已暂停", exact=True).wait_for()
            await press(page.get_by_role("button", name="继续扫描", exact=True))
            await page.get_by_text("检测与提取特征", exact=True).wait_for()
            await press(page.get_by_role("button", name="整理人物", exact=True))
            await press(page.get_by_role("button", name="未命名分组", exact=False))
            await press(page.get_by_role("button", name="查看脸框和照片"))
            dialog = page.get_by_role("dialog", name="照片中的人物")
            await dialog.get_by_role("button", name="选择人脸").wait_for()
            await press(dialog.get_by_role("button", name="关闭", exact=True))
            await press(page.get_by_role("checkbox", name="选择", exact=True))
            await press(page.get_by_role("button", name="登记人物", exact=True))
            person = page.get_by_role("dialog", name="登记人物")
            await person.get_by_role("textbox", name="姓名").fill("外婆")
            await press(person.get_by_role("button", name="确认", exact=True))
            await page.get_by_text("人物标注已更新", exact=True).wait_for()
            self.assertEqual(edit["name"], "外婆")
            self.assertEqual(edit["face_ids"], [11])
            self.assertEqual(edit["run"], 3)
            await press(page.get_by_role("button", name="撤销", exact=True))
            await page.get_by_role("button", name="撤销", exact=True).wait_for(state="detached")
            self.assertIsNone(edit)
            self.assertEqual(errors, [])
            await browser.close()

    async def test_desktop_and_touch(self):
        for mobile in [False, True]:
            with self.subTest(mobile=mobile):
                await self.run_review(mobile)
