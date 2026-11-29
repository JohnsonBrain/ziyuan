import { build } from 'vite'
import react from '@vitejs/plugin-react'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = __dirname
process.chdir(rootDir)
const distDir = path.resolve(rootDir, 'dist')
const assetsDir = path.resolve(distDir, 'assets')
const pubDir = path.resolve(rootDir, 'public')

console.log('Starting custom Vite build without .vite-temp...')

// Pre-clean assets in dist/assets before build to prevent Windows file-lock overwrite collisions
try {
  if (fs.existsSync(assetsDir)) {
    const files = fs.readdirSync(assetsDir)
    for (const file of files) {
      try {
        fs.unlinkSync(path.join(assetsDir, file))
      } catch (_) {}
    }
  }
} catch (_) {}

fs.mkdirSync(assetsDir, { recursive: true })

await build({
  configFile: false,
  root: rootDir,
  plugins: [react()],
  build: {
    copyPublicDir: false,
    target: 'es2020',
    outDir: distDir,
    emptyOutDir: false,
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

// Safely copy public files into dist without triggering Windows copyfile locking
try {
  if (fs.existsSync(pubDir)) {
    const files = fs.readdirSync(pubDir)
    for (const file of files) {
      const src = path.join(pubDir, file)
      const dst = path.join(distDir, file)
      if (fs.statSync(src).isFile()) {
        fs.writeFileSync(dst, fs.readFileSync(src))
      }
    }
  }
} catch (err) {
  console.warn('Public file copy notice:', err.message)
}

console.log('Vite build completed successfully!')
