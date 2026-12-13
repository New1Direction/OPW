import {defineConfig} from "@playwright/test";
import {fileURLToPath} from "node:url";
const cwd=fileURLToPath(new URL("../",import.meta.url));
const binary=process.platform==="linux"?"bin/weightlink-v2-linux-amd64":"bin/weightlink-v2";
const baseURL="http://127.0.0.1:18988";
export default defineConfig({
 testDir:".",testMatch:"browser.spec.mjs",workers:1,
 use:{baseURL,trace:"off",screenshot:"off"},
 webServer:{cwd,command:"python3 -B e2e/network.py "+binary+(process.env.WL_COMPOSE==="1"?" --compose":""),
   url:baseURL+"/config.json",reuseExistingServer:false,timeout:40000,gracefulShutdown:{signal:"SIGTERM",timeout:7000}},
 projects:["chromium","firefox","webkit"].map(browserName=>({name:browserName,use:{browserName,
   ...(browserName==="chromium" && process.env.WL_CHROMIUM_PATH ?
     {launchOptions:{executablePath:process.env.WL_CHROMIUM_PATH}} : {})}}))
});
