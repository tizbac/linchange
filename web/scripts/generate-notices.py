import json, re, os
from pathlib import Path
import urllib.request

ROOT=Path(__file__).resolve().parents[2]
WEB=ROOT/'web'

def extract_copyright(text):
    lines=[]
    for line in text.splitlines()[:30]:
        ln=line.strip()
        if re.match(r'^Copyright\b', ln) or '©' in ln:
            if ln not in lines: lines.append(ln)
        elif re.match(r'^\(c\)\s', ln):
            if ln not in lines: lines.append(ln)
        if len(lines)>=5: break
    return ' / '.join(lines)

# --- Go module metadata ---
import subprocess
raw=subprocess.check_output(['go','list','-m','-json','all'], cwd=ROOT)
dec=json.JSONDecoder(); s=raw.decode(); i=0; goinfo={}
while i < len(s):
    while i < len(s) and s[i].isspace(): i+=1
    if i >= len(s): break
    o,j=dec.raw_decode(s,i); i=j
    goinfo[o['Path']]=o
runtime=[]
for line in subprocess.check_output(['go','list','-deps','-f','{{if .Module}}{{.Module.Path}}{{if not .Module.Main}} {{.Module.Version}}{{end}}{{end}}','./cmd/linchange'], cwd=ROOT).decode().splitlines():
    if line.strip() and line.strip() not in runtime: runtime.append(line.strip())

def classify_go(text):
    up=text.upper()
    if 'GNU AFFERO GENERAL PUBLIC LICENSE' in up: return 'AGPL-3.0-or-later'
    if 'GNU GENERAL PUBLIC LICENSE' in up and 'VERSION 3' in up: return 'GPL-3.0-or-later'
    if 'MOZILLA PUBLIC LICENSE' in up: return 'MPL-2.0'
    if 'APACHE LICENSE' in up:
        if 'MIT AND APACHE' in text.lower() or 'COVERED BY TWO DIFFERENT LICENSES' in up: return 'MIT OR Apache-2.0'
        return 'Apache-2.0'
    if 'MIT LICENSE' in up or 'THE MIT LICENSE' in up or 'PERMISSION IS HEREBY GRANTED' in up: return 'MIT'
    if 'PERMISSION TO USE, COPY, MODIFY, AND DISTRIBUTE THIS SOFTWARE' in up: return 'ISC'
    if 'NEITHER THE NAME' in up and 'REDISTRIBUTION AND USE IN SOURCE AND BINARY' in up: return 'BSD-3-Clause'
    if 'REDISTRIBUTION AND USE IN SOURCE AND BINARY' in up: return 'BSD-2-Clause'
    return 'See license text'

go_components=[]
for line in runtime:
    parts=line.split()
    if parts[0]=='github.com/linchange/linchange': continue
    path=parts[0]; version=parts[1] if len(parts)>1 else ''
    d=goinfo.get(path,{}).get('Dir','')
    text=''
    if d and os.path.isdir(d):
        for f in sorted(os.listdir(d)):
            if re.match(r'(?i)^(licen[cs]e|copying|notice)(\..*)?$', f):
                p=os.path.join(d,f)
                if os.path.isfile(p):
                    t=open(p,errors='replace').read()
                    if len(t)>len(text): text=t
    license_id = 'MIT OR Apache-2.0' if path=='gopkg.in/yaml.v3' else classify_go(text)
    comp={'name': path, 'version': version, 'license': license_id}
    url='https://'+path
    if ' ' not in path: comp['url']=url
    cp=extract_copyright(text)
    if cp: comp['copyright']=cp
    go_components.append(comp)

# --- NPM runtime components ---
web_pkgs = [
    ('@angular/common', '22.3.4'), ('@angular/compiler', '22.3.4'), ('@angular/core', '22.3.4'),
    ('@angular/forms', '22.3.4'), ('@angular/localize', '22.3.4'), ('@angular/platform-browser', '22.3.4'),
    ('@angular/router', '22.3.4'),
    ('@fullcalendar/angular', '6.1.22'), ('@fullcalendar/core', '6.1.22'), ('@fullcalendar/daygrid', '6.1.22'),
    ('@fullcalendar/interaction', '6.1.22'), ('@fullcalendar/list', '6.1.22'), ('@fullcalendar/rrule', '6.1.22'),
    ('@fullcalendar/timegrid', '6.1.22'),
    ('@standard-schema/spec', None), ('@tinymce/tinymce-angular', '9.1.2'),
    ('dhtmlx-gantt', '10.1.2'), ('preact', '10.12.1'), ('rrule', '2.8.1'), ('rxjs', '7.8.2'),
    ('tinymce', '8.11.1'), ('tslib', '2.9.1'), ('zod', '4.6.7'),
]
def pkg_dir(name):
    p=WEB/'node_modules'/name
    return p if (p/'package.json').exists() else None
def read_license_for(pkg_path):
    text=''
    for f in sorted(os.listdir(pkg_path)):
        if re.match(r'(?i)^(licen[cs]e|copying|notice)(\..*)?$', f):
            p=pkg_path/f
            if p.is_file():
                t=p.read_text(errors='replace')
                if len(t)>len(text): text=t
    return text
web_components=[]
for name, wantver in web_pkgs:
    d=pkg_dir(name)
    if not d:
        print('missing web pkg', name); continue
    pj=json.loads((d/'package.json').read_text())
    ver=pj.get('version')
    lic=pj.get('license')
    if isinstance(lic, dict): lic=lic.get('type','')
    if name=='tinymce': lic='GPL-2.0-or-later'
    elif not lic: lic='MIT'
    text=read_license_for(d)
    comp={'name': name, 'version': ver, 'license': lic}
    repo=pj.get('repository')
    if isinstance(repo, dict): repo=repo.get('url') or repo.get('directory')
    if isinstance(repo,str) and repo:
        repo=re.sub(r'^git\+','',repo).replace('git://','https://')
        if repo.startswith('github:'): repo='https://github.com/'+repo[7:]
        comp['url']=repo
    if name=='tinymce':
        comp['copyright']='Copyright (c) 2025 Ephox Corporation DBA Tiny Technologies, Inc.'
        licmd=(d/'license.md').read_text(errors='replace').strip()
        notices=(d/'notices.txt').read_text(errors='replace').strip()
        comp['notice']=licmd+'\n\nThird-party notices bundled with TinyMCE:\n'+notices
    elif name=='rrule':
        full=(d/'LICENCE').read_text(errors='replace')
        cps=[]; grab=False
        for line in full.splitlines():
            l=line.strip()
            if l.startswith('rrule.js:') or l.startswith('python-dateutil -'):
                cps.append(l); grab=True; continue
            if grab:
                if l.startswith('Copyright') and l not in cps: cps.append(l)
                elif l.startswith('Redistribution') or l.startswith('All rights'): grab=False
        comp['copyright']=' / '.join(cps)
        comp['notice']='Includes portions based on python-dateutil; see the rrule.js LICENCE for the full copyright notices.'
    else:
        cp=extract_copyright(text)
        if cp: comp['copyright']=cp
    web_components.append(comp)

web_components.extend([
    {'name':'DOMPurify','version':'3.5.0','license':'MPL-2.0 OR Apache-2.0','copyright':'Copyright (c) Cure53 and other contributors','url':'https://github.com/cure53/DOMPurify','notice':'Bundled with TinyMCE; linchange uses the Apache-2.0 option.'},
    {'name':'PrismJS','version':'1.30.0','license':'MIT','copyright':'Copyright (c) Lea Verou and PrismJS contributors','url':'https://github.com/PrismJS/prism','notice':'Bundled with TinyMCE.'},
    {'name':'prism-themes','version':'1.9.0','license':'MIT','copyright':'Copyright (c) Lea Verou and prism-themes contributors','url':'https://github.com/PrismJS/prism-themes','notice':'Bundled with TinyMCE.'},
    {'name':'regenerator-runtime','license':'MIT','copyright':'Copyright (c) 2014-present, Facebook, Inc.','url':'https://github.com/facebook/regenerator','notice':'Bundled in the TinyMCE silver theme.'},
])

storytold_apps = [
    ('WordCraft','wordcraft'),('GridCraft','gridcraft'),('CADCraft','cadcraft'),('DeckCraft','deckcraft'),
    ('PdfCraft','pdfcraft'),('PhotoCraft','photocraft'),('VectorCraft','vectorcraft'),('FilmCraft','filmcraft'),
    ('LightCraft','lightcraft'),('EffectCraft','effectcraft'),('DesignCraft','designcraft'),('FigCraft','figcraft'),
    ('TextureCraft','texturecraft'),('MaterialCraft','materialcraft'),('SoundCraft','soundcraft'),
    ('Craft Anything','craft-anything'),
]
craft=[]
for label, slug in storytold_apps:
    craft.append({'name':label,'license':'MIT OR Apache-2.0','copyright':f'Copyright (c) 2026 ArtCraft Team and the {label} contributors.','url':f'https://github.com/storytold/{slug}','notice':'Brand names and logos are trademarks of the ArtCraft Team and are not covered by the code licence. Bundled fonts are under SIL OFL 1.1.'})
craft += [
    {'name':'SolidCraft','license':'MIT OR Apache-2.0','copyright':'Copyright (c) 2026 SolidCraft contributors.','url':'https://github.com/tangency-labs/solidcraft','notice':'Branding and artwork are under the SolidCraft Brand Licence; bundled third-party components keep their own licences.'},
    {'name':'SCADCraft','license':'MIT OR Apache-2.0','copyright':'Copyright (c) 2026 Tiziano Bacocco (SCADCraft wrapper); Copyright (c) 2026 The OpenRSCAD Authors (OpenRSCAD components).','url':'https://github.com/tizbac/scadcraft','notice':'SCADCraft is a small wrapper by Tiziano Bacocco around OpenRSCAD (https://github.com/matthova/openrscad), which provides the OpenSCAD-compatible language front end and geometry renderer; SCADCraft adds the egui desktop/browser UI, runners, CLI wrapper, file handling and exports. It also uses Storytold craft-mesh.'},
    {'name':'MathCraft','license':'GPL-2.0-or-later','copyright':'Copyright (c) 2026 Tiziano Bacocco','url':'https://github.com/tizbac/mathcraft'},
    {'name':'ElectCraft','license':'GPL-3.0-or-later','copyright':'Copyright (c) 2026 Tiziano Bacocco','url':'https://github.com/tizbac/electcraft'},
    {'name':'LaTeXCraft','license':'GPL-3.0-or-later','copyright':'Copyright (c) 2026 Tiziano Bacocco','url':'https://github.com/tizbac/latexcraft','notice':'LyX-style editor for .lyx documents. Bundles MathJax fonts (Apache-2.0, The MathJax Consortium) and DejaVu Sans Bold (DejaVu/Bitstream Vera licence); equation layout adapted from StoryTold GridCraft gridcraft-math (MIT OR Apache-2.0). In linchange Files, referenced sibling files are fetched read-only over WebDAV.'},
    {'name':'acadrust (inside CADCraft)','license':'MPL-2.0','copyright':'Copyright (c) 2021 Albert Domenech (ACadSharp portions) and the acadrust contributors.','url':'https://github.com/storytold/acadrust','notice':'Pure-Rust DXF/DWG library used unmodified as a separate dependency through craft-dwg, including the browser build. Source for the pinned revision is https://github.com/storytold/acadrust/tree/468b9d8e317755209020d5d3f2f1c8a76210c47f . Includes code ported from ACadSharp.'},
    {'name':'FieldCraft','license':'MIT OR Apache-2.0','copyright':'Copyright (c) 2026 FieldCraft contributors.','url':'https://github.com/tizbac/fieldcraft','notice':'Browser build of FieldCraft with the Craft host bridge and read-only WebDAV loading of design and mesh files referenced by .fc models. Bundled third-party components retain their own licences; see the upstream NOTICE and THIRD-PARTY-LICENSES notices.'},
    {'name':'CamCraft','license':'Apache-2.0','copyright':'Copyright (c) 2026 CamCraft contributors.','url':'https://github.com/tizbac/Camcraft','notice':'Browser build of CamCraft with the Craft host bridge for .camproj projects. CamCraft is an independent clean-room CAM project; third-party components retain their own licences.'},
    {'name':'LayoutCraft','license':'MIT OR Apache-2.0','copyright':'Copyright (c) 2026 LayoutCraft contributors.','url':'https://github.com/tizbac/LayoutCraft','notice':'Browser build of LayoutCraft with the Craft host bridge for .vsdx drawings: linchange Files opens and saves drive drawings over the bridge, while exports stay downloads. LayoutCraft is an independent Visio-compatible diagram editor; bundled third-party components retain their own licences (see its THIRD-PARTY-NOTICES.txt).'},
    {'name':'OpenPCB','license':'AGPL-3.0-or-later','copyright':'Copyright (c) 2026 OpenPCB contributors.','url':'https://github.com/tizbac/OpenPCB','notice':'Sidecar build of OpenPCB with the Craft host bridge and the .openpcb project file (design snapshot import/export). OpenPCB is an independent AGPL-3.0-or-later PCB design suite run as a separate service; bundled third-party components retain their own licences.'},
    {'name':'MarkText (Muya)','version':'0.2.0','license':'MIT','copyright':'Copyright (c) 2018-present Luo Ran and the MarkText contributors.','url':'https://github.com/marktext/muya','notice':'Markdown editor core @muyajs/core from MarkText, assembled by linchange into the MarkText craft wrapper. Bundles KaTeX, Mermaid, Prism and other third-party components under their own licences.'},
    {'name':'Blender (blender-wasm)','version':'1.0.0','license':'GPL-2.0-or-later','copyright':'Copyright (C) 2026 Puter Technologies Inc. and the blender-wasm contributors. Blender is Copyright (C) Blender Foundation and contributors.','url':'https://github.com/HeyPuter/blender-wasm','notice':'Blender compiled to WebAssembly with a WebGPU backend, packaged separately as linchange-blender with linchange\'s offline Craft host bridge. Upstream release blender8-1.tar.gz is SHA-256 pinned. Blender source is available at https://projects.blender.org/blender/blender .'},
]
# CADCraft ships from the linchange fork so the browser build includes pure-Rust DWG import via craft-dwg.
for c in craft:
    if c['name'] == 'CADCraft':
        c['url'] = 'https://github.com/tizbac/cadcraft'
        c['notice'] = 'Brand names and logos are trademarks of the ArtCraft Team and are not covered by the code licence. Bundled fonts are under SIL OFL 1.1. The linchange fork builds the DWG bridge for wasm32 in-process with acadrust (MPL-2.0).'

dev_specs = [
    ('@angular/build',None,'MIT'),('@angular/cli',None,'MIT'),('@angular/compiler-cli',None,'MIT'),
    ('@playwright/test',None,'Apache-2.0'),('@tailwindcss/postcss',None,'MIT'),('imapflow',None,'MIT'),
    ('jsdom',None,'MIT'),('postcss',None,'MIT'),('prettier',None,'MIT'),('tailwindcss',None,'MIT'),
    ('typescript',None,'Apache-2.0'),('vitest',None,'MIT'),
]
dev=[]
for name, ver, fallback_lic in dev_specs:
    d=pkg_dir(name)
    actual_ver=ver; lic=fallback_lic
    if d:
        pj=json.loads((d/'package.json').read_text())
        actual_ver=pj.get('version',ver)
        l=pj.get('license')
        if isinstance(l,str) and l: lic=l
    dev.append({'name':name,'version':actual_ver or '','license':lic})
dev.append({'name':'Go toolchain','version':'1.27.5','license':'BSD-3-Clause','url':'https://go.dev/'})

def strip_leading_copyright(text):
    lines=text.splitlines(); out=[]; started=False
    for ln in lines:
        if not started and (re.search(r'copyright|\(c\)\s|©', ln, re.I) or not ln.strip()): continue
        if not started and not ln.strip(): continue
        started=True; out.append(ln)
    return '\n'.join(out).strip()

mit_text="MIT License\n\n"+strip_leading_copyright((WEB/'node_modules/preact/LICENSE').read_text())
apache_text=(Path(goinfo['github.com/arran4/golang-ical']['Dir'])/'LICENSE').read_text().strip()
bsd3_text='''BSD 3-Clause License

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.

2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.'''
isc_text='ISC License\n\n'+strip_leading_copyright((Path(goinfo['github.com/coder/websocket']['Dir'])/'LICENSE.txt').read_text())
zero_bsd='0BSD License\n\n'+strip_leading_copyright((WEB/'node_modules/tslib/LICENSE.txt').read_text())
def gnu_text(url, fallback):
    try:
        return Path(fallback).read_text().strip()
    except OSError:
        with urllib.request.urlopen(url) as resp:
            return resp.read().decode().strip()

mpl2=gnu_text('https://www.mozilla.org/media/MPL/2.0/index.txt','/tmp/opencode/MPL-2.0.txt')
ofl11=gnu_text('https://openfontlicense.org/documents/OFL.txt','/tmp/opencode/OFL-1.1.txt')
gpl2=gnu_text('https://www.gnu.org/licenses/old-licenses/gpl-2.0.txt','/tmp/opencode/GPL-2.0.txt')
gpl3=gnu_text('https://www.gnu.org/licenses/gpl-3.0.txt','/tmp/opencode/GPL-3.0.txt')
agpl3=(ROOT/'LICENSE').read_text().strip()
if 'GNU AFFERO' not in agpl3:
    agpl3=gnu_text('https://www.gnu.org/licenses/agpl-3.0.txt','/tmp/opencode/AGPL-3.0.txt')
tinymce_license=(WEB/'node_modules/tinymce/license.md').read_text().strip()
tinymce_notices=(WEB/'node_modules/tinymce/notices.txt').read_text().strip()

license_texts={
    'MIT':mit_text,'Apache-2.0':apache_text,'BSD-3-Clause':bsd3_text,'ISC':isc_text,
    '0BSD':zero_bsd,'GPL-2.0-or-later':gpl2,'GPL-3.0-or-later':gpl3,
    'AGPL-3.0-or-later':agpl3,'MPL-2.0':mpl2,'OFL-1.1':ofl11,
    'TinyMCE':tinymce_license+'\n\nThird-party notices:\n'+tinymce_notices,
}

def ts(v): return json.dumps(v, ensure_ascii=False)
lines=['// Generated from go.mod, package.json and the installed licence files.','// Keep in sync when dependencies change (see web/scripts/generate-notices.py).\n',
'export interface ThirdPartyComponent {','  name: string;','  version?: string;','  license: string;','  copyright?: string;','  url?: string;','  notice?: string;','}\n',
'export const LICENSE_TEXTS: Record<string, string> = {']
for k,v in license_texts.items(): lines.append(f'  {ts(k)}: {ts(v)},')
lines.append('};\n')
def emit(name, arr):
    lines.append(f'export const {name}: ThirdPartyComponent[] = [')
    for c in arr:
        parts=[]
        for key in ['name','version','license','copyright','url','notice']:
            if c.get(key): parts.append(f'{key}: {ts(c[key])}')
        lines.append('  { '+', '.join(parts)+' },')
    lines.append('];\n')
go_components.sort(key=lambda c: c['name'].lower())
web_components.sort(key=lambda c: c['name'].lower())
emit('GO_COMPONENTS', go_components)
emit('WEB_COMPONENTS', web_components)
emit('CRAFT_APPS', craft)
emit('DEV_TOOLS', dev)
out='\n'.join(lines)
(ROOT/'web/src/app/about/third-party-notices.ts').write_text(out)
print('wrote',len(out),'bytes',len(go_components),len(web_components),len(craft),len(dev))
