import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'
import fs from 'fs'

const outDir = path.resolve(__dirname, '../../static/dist')

// emptyOutDir wipes static/dist, including the tracked .gitkeep that lets
// `go build` (go:embed all:dist) work before the frontend has been built.
// Put it back after every build so the git tree stays clean.
function keepGitkeep(): Plugin {
  return {
    name: 'keep-gitkeep',
    apply: 'build',
    closeBundle() {
      fs.writeFileSync(path.join(outDir, '.gitkeep'), '')
    },
  }
}

// https://vite.dev/config/
export default defineConfig({
  plugins: [react(), keepGitkeep()],
  build: {
    // Output to static/dist so Go can embed it
    outDir,
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
    },
  },
})
