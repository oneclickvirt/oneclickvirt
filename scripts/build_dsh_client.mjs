import { readFile, writeFile } from 'node:fs/promises'
const root = new URL('../', import.meta.url)
const dictionaries = Object.fromEntries(await Promise.all(['en', 'zh'].map(async lang => [lang, JSON.parse(await readFile(new URL('skills/' + lang + '.json', root), 'utf8'))])))
const location = new URL('skills/dsh-client.js', root), original = await readFile(location, 'utf8')
// DSH loads a single client script. Keep the terminal offline, lazy and private
// to this panel, without installing another copy of DSH or changing its globals.
const asset = file => readFile(new URL('node_modules/@xterm/' + file, root), 'utf8')
const library = async file => {
  const source = (await asset(file + '/lib/' + file + '.js')).replace(/\/\/# sourceMappingURL=.*/, '').trim()
  return '((module, exports = module.exports) => { ' + source + '\nreturn module.exports })({ exports: {} })'
}
const license = [...new Set(await Promise.all(['xterm/LICENSE', 'addon-fit/LICENSE'].map(asset)))].join('\n')
const css = (await asset('xterm/css/xterm.css')).replace(/^\.xterm/gm, '.ocv-tty .xterm')
const assets = [
  '/* ' + license + ' */',
  'return { ...' + await library('xterm') + ', ...' + await library('addon-fit') + ', css: ' + JSON.stringify(css) + ' }',
].join('\n')
const updated = original.replace(/const dictionaries = \/\* OCV_LOCALES \*\/ .*/, () => 'const dictionaries = /* OCV_LOCALES */ ' + JSON.stringify(dictionaries))
  .replace(/(\/\* OCV_XTERM \*\/)[\s\S]*?(\/\* END_OCV_XTERM \*\/)/, (_, start, end) => start + '\n' + assets + '\n' + end)
if (!updated.includes('/* END_OCV_XTERM */')) throw new Error('Missing xterm build marker')
if (process.argv.includes('--check')) { if (updated.replaceAll('\r\n', '\n') !== original.replaceAll('\r\n', '\n')) throw new Error('Run npm run build to update the DSH client') }
else if (updated !== original) await writeFile(location, updated)
