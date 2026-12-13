import {defineConfig} from "@playwright/test";
import {fileURLToPath} from "node:url";

const port=18989;
const baseURL="http://127.0.0.1:"+port;
export default defineConfig({
  testDir:".", testMatch:["download.spec.mjs","catalog.spec.mjs","pool.spec.mjs","pilot.spec.mjs"], workers:1,
  use:{
    baseURL, browserName:"chromium", serviceWorkers:"block", acceptDownloads:false,
    launchOptions:process.env.WL_CHROMIUM_PATH ? {executablePath:process.env.WL_CHROMIUM_PATH} : {}
  },
  webServer:{
    cwd:fileURLToPath(new URL("../docs/",import.meta.url)),
    command:"python3 -B -m http.server "+port+" --bind 127.0.0.1",
    url:baseURL+"/models.json", reuseExistingServer:false
  }
});
