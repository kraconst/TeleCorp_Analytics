const { createRequire } = require('node:module');
const { resolve } = require('node:path');
const frontend = createRequire(resolve('frontend/package.json'));
const { chromium, expect } = frontend('@playwright/test');

async function smoke(baseURL) {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ baseURL });
    const status = async (path) => (await page.request.get(path, { maxRedirects: 0 })).status();
    await expect.poll(() => status('/api/health').catch(() => 0), { timeout: 15000 }).toBe(200);
    expect(await status('/api/metrics')).toBe(404);
    expect(await status('/api/chats')).toBe(401);

    // A 401 switches the app shell to the full-page login form.
    await page.goto('/employees');
    await page.getByLabel('Email', { exact: true }).fill('owner@example.invalid');
    await page.getByLabel('Пароль', { exact: true }).fill(process.env.CI_LOGIN_PASSWORD);
    const responseFor = (method, path) => page.waitForResponse((response) =>
      response.request().method() === method && response.url() === baseURL + path);
    const [login, employees] = await Promise.all([
      responseFor('POST', '/api/auth/login'),
      responseFor('GET', '/api/employees?company_id=1'),
      page.getByRole('button', { name: 'Войти', exact: true }).click(),
    ]);
    expect(login.status()).toBe(200);
    expect(employees.status()).toBe(200);
    expect(await employees.json()).toContainEqual(
      expect.objectContaining({ id: 1, name: 'CI Employee' }),
    );
    await expect(page.getByRole('listitem').getByText('CI Employee', { exact: true })).toBeVisible();
  } finally {
    await browser.close();
  }
}

smoke(process.argv[2]).catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
