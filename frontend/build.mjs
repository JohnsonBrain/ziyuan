import { build } from 'vite'
import react from '@vitejs/plugin-react'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = __dirname
process.chdir(rootDir)
const distDir = path.resolve(rootDir, 'dist')

// esbuild spills large chunks into a temp file and deletes it right after. On Windows that
// delete can be refused ("Access is denied") when %TEMP% is locked by antivirus or carries
// restrictive ACLs (sandboxed shells do this), which aborts renderChunk and fails the whole
// build. Point it at a directory inside the project, where the build always has write access.
const esbuildTmpDir = path.resolve(rootDir, 'node_modules', '.cache', 'esbuild-tmp')
fs.mkdirSync(esbuildTmpDir, { recursive: true })
process.env.TEMP = esbuildTmpDir
process.env.TMP = esbuildTmpDir

const staging = fs.mkdtempSync(path.join(rootDir, '.dist-build-'))
const next = path.join(staging, 'next')
const previous = path.join(staging, 'previous')
try {
  await build({
    configFile: false,
    root: rootDir,
    plugins: [react()],
    build: {
      target: 'es2020',
      outDir: next,
      chunkSizeWarningLimit: 800,
      rollupOptions: {
        output: {
          manualChunks: {
            'vendor-react': ['react', 'react-dom'],
            'vendor-hls': ['hls.js'],
            'vendor-icons': ['lucide-react'],
          },
        },
      },
    },
  })
  fs.accessSync(path.join(next, 'index.html'))
  if (fs.existsSync(distDir)) fs.renameSync(distDir, previous)
  try {
    fs.renameSync(next, distDir)
  } catch (publishError) {
    if (fs.existsSync(previous)) {
      try {
        fs.renameSync(previous, distDir)
      } catch (restoreError) {
        throw new AggregateError([publishError, restoreError], `Previous build preserved at ${previous}`)
      }
    }
    throw publishError
  }
  if (fs.existsSync(previous)) fs.rmSync(previous, { recursive: true, maxRetries: 3 })
} finally {
  if (!fs.existsSync(previous)) {
    fs.rmSync(staging, { recursive: true, maxRetries: 3 })
  }
}

console.log('Vite build completed successfully!')
