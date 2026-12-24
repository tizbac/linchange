/* linchange-hosted bridge for HeyPuter/blender-wasm.
 *
 * The upstream release demo assumes a single-user browser folder and the File
 * System Access API. In linchange Files the document lives in the drive, so
 * this bridge:
 *
 *   - receives the file over the Craft host bridge (`blender:open` / `new`),
 *   - mounts a WasmFS FsProvider at /mnt/linchange containing the opened file
 *     and, when the host sends the read-only WebDAV capability, the sibling
 *     files of the document's folder,
 *   - launches the file by putting its path on Blender's command line,
 *   - sends every Blender save back as `blender:save` bytes,
 *   - exposes `window.blender.execute('file.save', {})` for the host.
 *
 * Blender's own splash loader remains the visible progress UI; the host frame
 * overlay covers the initial download and is cleared when assets are ready.
 */
(function () {
  'use strict';

  var APP_VERSION = '1.0.0';
  var CONTRACT_VERSION = '1';
  var params = new URLSearchParams(window.location.search);
  var hostMode = params.get('host') === 'parent' && window.parent && window.parent !== window;
  var MOUNT_ID = 1; // 0 is the decompressed /assets tar provider
  var MOUNT_POINT = '/mnt/linchange';
  var encoder = new TextEncoder();

  var currentName = 'Untitled.blend';
  var initialName = '';
  var dirty = false;
  var postedDirty = null;
  var readySent = false;
  var failedPosted = false;
  var launched = false;
  var launchRequested = false;
  var pickerBusy = false;
  var runtimeReady = false;
  var moduleRef = null;
  var providerMounted = false;
  var syntheticSave = false;
  var saveInFlight = null;
  var saveWaiters = [];
  var runtimeWaiters = [];
  var webdavBase = '/webdav/';
  var webdavToken = '';
  var webdavLoadPromise = null;
  var lastPointer = null;

  // The virtual folder exposed to Blender at MOUNT_POINT. Files are lazy when
  // they come from WebDAV: only the listing is fetched up front.
  var entries = new Map(); // relpath -> { size, isDir, url? }
  var children = new Map(); // dir relpath -> Set of child names
  var fileData = new Map(); // relpath -> Uint8Array
  var folderDirty = false;
  children.set('', new Set());

  function basename(name) {
    var value = String(name || '').trim().replace(/\\/g, '/');
    var slash = value.lastIndexOf('/');
    if (slash >= 0) value = value.slice(slash + 1);
    return value.slice(0, 255);
  }

  function normalizePath(value) {
    return String(value || '').split('/').filter(function (part) {
      return part && part !== '.';
    }).join('/');
  }

  function addParentDirs(rel) {
    var parts = rel.split('/');
    parts.pop();
    var dir = '';
    for (var i = 0; i < parts.length; i++) {
      var name = parts[i];
      if (!name || name === '..') continue;
      var next = dir ? dir + '/' + name : name;
      if (!entries.has(next)) entries.set(next, { size: 0, isDir: true });
      if (!children.has(next)) children.set(next, new Set());
      if (!children.has(dir)) children.set(dir, new Set());
      children.get(dir).add(name);
      dir = next;
    }
  }

  function addEntry(rel, meta) {
    rel = normalizePath(rel);
    if (!rel) return;
    var parts = rel.split('/');
    if (parts.some(function (p) { return p === '..'; })) return;
    addParentDirs(rel);
    var existing = entries.get(rel) || {};
    entries.set(rel, {
      size: meta && typeof meta.size === 'number' ? meta.size : (existing.size || 0),
      isDir: meta ? Boolean(meta.isDir) : false,
      url: meta && meta.url ? meta.url : existing.url,
    });
    if (!meta || !meta.isDir) {
      var parent = parts.slice(0, -1).join('/');
      if (!children.has(parent)) children.set(parent, new Set());
      children.get(parent).add(parts[parts.length - 1]);
    } else {
      if (!children.has(rel)) children.set(rel, new Set());
      var parentDir = parts.slice(0, -1).join('/');
      if (!children.has(parentDir)) children.set(parentDir, new Set());
      children.get(parentDir).add(parts[parts.length - 1]);
    }
  }

  function removeEntry(rel) {
    rel = normalizePath(rel);
    if (!rel) return;
    entries.delete(rel);
    fileData.delete(rel);
    var parts = rel.split('/');
    var parent = parts.slice(0, -1).join('/');
    if (children.has(parent)) children.get(parent).delete(parts[parts.length - 1]);
    // Remove emptiness below the removed directory.
    var prefix = rel + '/';
    Array.from(entries.keys()).forEach(function (key) {
      if (key.indexOf(prefix) === 0) {
        entries.delete(key);
        fileData.delete(key);
        children.delete(key);
      }
    });
    children.delete(rel);
  }

  function addInitialFile(name, bytes) {
    currentName = basename(name) || currentName;
    initialName = currentName;
    var data = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
    addEntry(currentName, { size: data.byteLength, isDir: false });
    fileData.set(currentName, data);
  }

  var provider = {
    async stat(path) {
      var rel = normalizePath(path);
      if (rel === '') return { size: 0, isDir: true };
      var entry = entries.get(rel);
      if (!entry) return null;
      if (entry.isDir) return { size: 0, isDir: true };
      var data = fileData.get(rel);
      return { size: data ? data.byteLength : (entry.size || 0), isDir: false };
    },
    readdir(path) {
      var rel = normalizePath(path);
      var set = children.get(rel);
      if (!set) throw new Error('linchange-fs: no such directory ' + path);
      return Array.from(set);
    },
    async readFile(path) {
      var rel = normalizePath(path);
      var data = fileData.get(rel);
      if (data) return data;
      var entry = entries.get(rel);
      if (!entry || entry.isDir) throw new Error('linchange-fs: no such file ' + path);
      if (!entry.url || !webdavToken) throw new Error('linchange-fs: file is not loaded ' + path);
      var response = await fetch(entry.url, {
        method: 'GET',
        credentials: 'same-origin',
        headers: { 'X-Linchange-WebDAV-Token': webdavToken },
      });
      if (!response.ok) throw new Error('linchange-fs: HTTP ' + response.status + ' for ' + path);
      var bytes = new Uint8Array(await response.arrayBuffer());
      fileData.set(rel, bytes);
      entry.size = bytes.byteLength;
      return bytes;
    },
    async writeFile(path, data) {
      var rel = normalizePath(path);
      var bytes = data instanceof Uint8Array ? data.slice() : new Uint8Array(data);
      addEntry(rel, { size: bytes.byteLength, isDir: false });
      fileData.set(rel, bytes);
      if (hostMode && /\.blend$/i.test(rel)) {
        emitSave(basename(rel), bytes);
      }
    },
    async mkdir(path) {
      var rel = normalizePath(path);
      if (!rel) return;
      addEntry(rel, { size: 0, isDir: true });
    },
    async unlink(path) {
      var rel = normalizePath(path);
      removeEntry(rel);
    },
    async rename(from, to) {
      var source = normalizePath(from);
      var target = normalizePath(to);
      if (fileData.has(source)) {
        var data = fileData.get(source);
        fileData.delete(source);
        fileData.set(target, data);
      }
      if (entries.has(source)) {
        var meta = entries.get(source);
        removeEntry(source);
        addEntry(target, meta);
      }
    },
  };

  function postToHost(message, transfer) {
    if (!hostMode) return;
    try {
      window.parent.postMessage(message, window.location.origin, transfer || []);
    } catch (err) {
      console.error('linchange bridge postMessage failed:', err);
    }
  }

  function postFailed(error) {
    if (failedPosted) return;
    failedPosted = true;
    var text = error && error.message ? error.message : String(error);
    if (hostMode) postToHost({ type: 'blender:failed', error: text });
  }

  function setDirty(value, forcePost) {
    dirty = Boolean(value);
    if (hostMode && (forcePost || postedDirty !== dirty)) {
      postedDirty = dirty;
      postToHost({ type: 'blender:dirty', dirty: dirty });
    }
  }

  function decodeBytes(bytes) {
    if (bytes == null) return Promise.resolve(new Uint8Array(0));
    if (bytes instanceof Uint8Array) return Promise.resolve(bytes);
    if (bytes instanceof ArrayBuffer) return Promise.resolve(new Uint8Array(bytes));
    if (ArrayBuffer.isView(bytes)) {
      return Promise.resolve(new Uint8Array(bytes.buffer, bytes.byteOffset, bytes.byteLength));
    }
    if (typeof Blob !== 'undefined' && bytes instanceof Blob) {
      return bytes.arrayBuffer().then(function (buffer) { return new Uint8Array(buffer); });
    }
    if (typeof bytes === 'string') return Promise.resolve(encoder.encode(bytes));
    if (Array.isArray(bytes)) return Promise.resolve(new Uint8Array(bytes));
    return Promise.resolve(new Uint8Array(0));
  }

  function downloadBytes(name, data) {
    var blob = new Blob([data], { type: 'application/octet-stream' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url;
    a.download = name || currentName || 'untitled.blend';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 15000);
  }

  function resolveSaveWaiters(name) {
    var waiters = saveWaiters.splice(0);
    waiters.forEach(function (waiter) {
      clearTimeout(waiter.timer);
      waiter.resolve({ ok: true, name: name });
    });
    saveInFlight = null;
  }

  function emitSave(name, bytes) {
    var clean = basename(name) || currentName || 'untitled.blend';
    var data = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
    if (!hostMode) {
      downloadBytes(clean, data);
      setDirty(false, true);
      return;
    }
    // A save under a different name (opened a sibling over WebDAV, or Save As)
    // becomes a new drive file; the host creates or follows it.
    var saveAs = Boolean(initialName && clean.toLowerCase() !== initialName.toLowerCase());
    var copy = new Uint8Array(data.byteLength);
    copy.set(data);
    initialName = clean;
    currentName = clean;
    postToHost({
      type: 'blender:save',
      name: clean,
      saveAs: saveAs,
      bytes: copy.buffer,
    }, [copy.buffer]);
    setDirty(false, true);
    resolveSaveWaiters(clean);
  }

  function parseWebDAVListing(xmlText) {
    var parser = new DOMParser();
    var doc = parser.parseFromString(xmlText, 'application/xml');
    if (doc.getElementsByTagName('parsererror').length) return;
    var base = new URL(webdavBase, window.location.href);
    var basePath = base.pathname;
    if (!basePath.endsWith('/')) basePath += '/';
    var responses = doc.getElementsByTagNameNS('DAV:', 'response');
    for (var i = 0; i < responses.length; i++) {
      var response = responses[i];
      var hrefEl = response.getElementsByTagNameNS('DAV:', 'href')[0];
      if (!hrefEl) continue;
      var rawHref = (hrefEl.textContent || '').trim();
      if (!rawHref) continue;
      var resolved;
      try {
        resolved = new URL(rawHref, base);
      } catch (err) {
        continue;
      }
      if (resolved.origin !== window.location.origin) continue;
      var pathname = resolved.pathname;
      if (pathname.indexOf(basePath) !== 0) continue;
      var relEncoded = pathname.slice(basePath.length);
      var trailingSlash = relEncoded.endsWith('/');
      relEncoded = relEncoded.replace(/\/+$/, '');
      if (!relEncoded) continue;
      var parts;
      try {
        parts = relEncoded.split('/').map(function (part) { return decodeURIComponent(part); });
      } catch (err) {
        continue;
      }
      if (parts.some(function (part) { return !part || part === '.' || part === '..'; })) continue;
      var rel = parts.join('/');
      var isDir = trailingSlash || response.getElementsByTagNameNS('DAV:', 'collection').length > 0;
      var sizeEl = response.getElementsByTagNameNS('DAV:', 'getcontentlength')[0];
      var size = sizeEl ? Number.parseInt(sizeEl.textContent || '0', 10) : 0;
      if (!Number.isFinite(size) || size < 0) size = 0;
      addEntry(rel, { isDir: isDir, size: isDir ? 0 : size, url: isDir ? '' : resolved.href });
    }
  }

  function loadWebDAVListing() {
    if (!webdavToken) return Promise.resolve();
    var url = webdavBase;
    var promise = fetch(url, {
      method: 'PROPFIND',
      credentials: 'same-origin',
      headers: {
        'Depth': 'infinity',
        'X-Linchange-WebDAV-Token': webdavToken,
      },
    }).then(function (response) {
      if (!response.ok) throw new Error('WebDAV PROPFIND: HTTP ' + response.status);
      return response.text();
    }).then(function (text) {
      parseWebDAVListing(text);
    }).catch(function (err) {
      console.warn('linchange Blender WebDAV listing failed:', err);
    });
    webdavLoadPromise = promise;
    return promise;
  }

  function dispatchSaveShortcut() {
    var canvas = document.getElementById('canvas');
    var target = canvas || document.body || window;
    function fire(type) {
      var event = new KeyboardEvent(type, {
        key: 's',
        code: 'KeyS',
        keyCode: 83,
        which: 83,
        charCode: 0,
        ctrlKey: true,
        metaKey: false,
        altKey: false,
        shiftKey: false,
        bubbles: true,
        cancelable: true,
      });
      try {
        if (event.keyCode !== 83) Object.defineProperty(event, 'keyCode', { get: function () { return 83; } });
        if (event.which !== 83) Object.defineProperty(event, 'which', { get: function () { return 83; } });
      } catch (err) {
        // Older engines ignore the override; the constructor fields are enough.
      }
      syntheticSave = true;
      try {
        target.dispatchEvent(event);
      } finally {
        syntheticSave = false;
      }
    }
    fire('keydown');
    fire('keyup');
  }

  function waitForRuntime(timeoutMs) {
    if (runtimeReady) return Promise.resolve();
    return new Promise(function (resolve, reject) {
      var waiter = { resolve: resolve, reject: reject };
      var timer = setTimeout(function () {
        var index = runtimeWaiters.indexOf(waiter);
        if (index >= 0) runtimeWaiters.splice(index, 1);
        reject(new Error('Blender is still starting'));
      }, timeoutMs || 20000);
      // Clear our own timer once resolved.
      waiter.resolve = function () {
        clearTimeout(timer);
        resolve();
      };
      waiter.reject = function (err) {
        clearTimeout(timer);
        reject(err);
      };
      runtimeWaiters.push(waiter);
    });
  }

  function requestSave() {
    if (!hostMode) {
      return waitForRuntime(20000).then(function () {
        return new Promise(function (resolve, reject) {
          saveWaiters.push({
            resolve: function (name) { resolve({ ok: true, name: name }); },
            reject: reject,
            timer: setTimeout(function () {
              reject(new Error('Blender did not save in time'));
            }, 20000),
          });
          dispatchSaveShortcut();
        });
      });
    }
    return waitForRuntime(20000).then(function () {
      if (saveInFlight) return saveInFlight;
      saveInFlight = new Promise(function (resolve, reject) {
        var waiter = {
          resolve: resolve,
          reject: reject,
          timer: setTimeout(function () {
            var index = saveWaiters.indexOf(waiter);
            if (index >= 0) saveWaiters.splice(index, 1);
            if (saveWaiters.length === 0) saveInFlight = null;
            reject(new Error('Blender did not save in time'));
          }, 10000),
        };
        saveWaiters.push(waiter);
        // Let Blender's event loop settle before the shortcut lands.
        setTimeout(dispatchSaveShortcut, 0);
      });
      return saveInFlight;
    });
  }

  function markDirtyFromInput() {
    if (!hostMode || !runtimeReady) return;
    setDirty(true);
  }

  function installHostHooks() {
    if (!hostMode) return;

    window.__blenderFileOpenHook = async function () {
      if (pickerBusy) return;
      if (!moduleRef || !moduleRef.ccall) return;
      pickerBusy = true;
      try {
        if (webdavLoadPromise) await webdavLoadPromise;
        moduleRef.ccall('blender_web_file_open_at', null, ['string'], [MOUNT_POINT + '/']);
      } catch (err) {
        console.warn('linchange Blender open hook failed:', err);
      } finally {
        pickerBusy = false;
      }
    };

    window.__blenderSaveDownload = function (path) {
      try {
        var data = moduleRef.FS.readFile(path);
        var name = basename(path) || currentName || 'untitled.blend';
        var copy = new Uint8Array(data.length);
        copy.set(data);
        try { moduleRef.FS.unlink(path); } catch (err) { /* temp already gone */ }
        emitSave(name, copy);
      } catch (err) {
        console.error('linchange Blender save hook failed:', err);
        var failure = new Error('Blender could not save the file: ' + (err && err.message || err));
        var waiters = saveWaiters.splice(0);
        waiters.forEach(function (waiter) {
          clearTimeout(waiter.timer);
          waiter.reject(failure);
        });
        saveInFlight = null;
      }
    };

    // Save As and the File System Access path are not used in host mode: the
    // runtime is told has_fsaccess=0 so every save routes through the hook.
    window.__blenderSaveHook = function () {
      requestSave().catch(function (err) {
        console.warn('linchange Blender save hook:', err);
      });
    };
  }

  function wrapModule(mod) {
    if (!hostMode || !mod || mod.__linchangeBridgeWrapped) return;
    mod.__linchangeBridgeWrapped = true;

    var originalInit = mod.onRuntimeInitialized;
    mod.onRuntimeInitialized = function () {
      var result;
      try {
        if (typeof originalInit === 'function') result = originalInit.apply(this, arguments);
      } catch (err) {
        console.error('Blender runtime init failed:', err);
      }
      try {
        moduleRef = mod;
        if (!mod.geckoProviders) mod.geckoProviders = {};
        mod.geckoProviders[MOUNT_ID] = provider;
        try {
          if (mod.FS && typeof mod.FS.mkdir === 'function') mod.FS.mkdir('/mnt');
        } catch (err) { /* /mnt may exist */ }
        try {
          var rc = mod.ccall('blender_web_mount_provider', 'number', ['number', 'string'],
            [MOUNT_ID, MOUNT_POINT]);
          providerMounted = rc === 0;
          if (!providerMounted) console.error('linchange Blender: provider mount failed (' + rc + ')');
        } catch (err) {
          console.error('linchange Blender: provider mount error', err);
        }
        try {
          mod.ccall('blender_web_set_has_fsaccess', null, ['number'], [0]);
        } catch (err) {
          console.warn('linchange Blender: set_has_fsaccess failed', err);
        }
        installHostHooks();
        runtimeReady = true;
        var waiters = runtimeWaiters.splice(0);
        waiters.forEach(function (waiter) { waiter.resolve(); });
      } catch (err) {
        console.error('linchange Blender runtime bridge failed:', err);
        postFailed(err);
      }
      return result;
    };

    var originalAbort = mod.onAbort;
    mod.onAbort = function (what) {
      try {
        if (typeof originalAbort === 'function') return originalAbort.apply(this, arguments);
      } catch (err) {
        console.error('Blender abort handler failed:', err);
      } finally {
        postFailed(new Error('Blender failed to start: ' + String(what || 'aborted')));
      }
    };
  }

  // Intercept the Module object the upstream demo assigns just before it
  // loads blender.js, so the provider is mounted before Blender's main() reads
  // its command-line file argument.
  var moduleValue;
  var wrappedModules = new WeakSet();
  try {
    Object.defineProperty(window, 'Module', {
      configurable: true,
      enumerable: true,
      get: function () { return moduleValue; },
      set: function (value) {
        if (value && typeof value === 'object' && hostMode && !wrappedModules.has(value)) {
          wrappedModules.add(value);
          wrapModule(value);
        }
        moduleValue = value;
      },
    });
  } catch (err) {
    console.warn('linchange Blender: cannot intercept Module', err);
  }

  function launchIfReady() {
    if (!hostMode || launchRequested) return;
    var button = document.getElementById('start-btn');
    if (!button || button.disabled) return;
    launchRequested = true;
    launched = true;
    button.click();
  }

  function beginHostLaunch() {
    // Set Blender's command line argument before the Launch button is clicked.
    if (initialName && fileData.has(initialName)) {
      window.__BARGS = [MOUNT_POINT + '/' + initialName];
    } else {
      window.__BARGS = [];
    }
    setDirty(false, true);
    launchIfReady();
  }

  function handleHostOpen(data) {
    decodeBytes(data.bytes).then(function (bytes) {
      addInitialFile(data.name || currentName, bytes);
      beginHostLaunch();
    }).catch(function (err) {
      postFailed(err);
    });
  }

  function handleHostNew(data) {
    currentName = basename(data.name) || currentName;
    initialName = currentName;
    // A brand new document is saved under the name the host gave it.
    addEntry(currentName, { size: 0, isDir: false });
    beginHostLaunch();
  }

  function onMessage(event) {
    if (!hostMode) return;
    if (event.source !== window.parent || event.origin !== window.location.origin) return;
    var data = event.data;
    if (!data || typeof data !== 'object') return;
    switch (data.type) {
      case 'blender:open':
        handleHostOpen(data);
        break;
      case 'blender:new':
        handleHostNew(data);
        break;
      case 'blender:webdav':
        webdavBase = data.url || '/webdav/';
        webdavToken = data.token || '';
        if (webdavToken) loadWebDAVListing();
        break;
      default:
        break;
    }
  }

  var readyTimer = null;
  function checkAssetsReady() {
    if (!hostMode || readySent || failedPosted) return;
    var card = document.getElementById('stage-card');
    if (!card || card.dataset.phase !== 'ready') return;
    // Give the GPU probe one tick to settle before deciding whether it is
    // fatal; assets readiness is set before the probe callback occasionally.
    if (!readyTimer) {
      readyTimer = setTimeout(function () {
        readyTimer = null;
        if (readySent || failedPosted) return;
        var warning = document.getElementById('gpu-warning');
        var ackRow = document.getElementById('gpu-ack-row');
        var fatal = warning && !warning.hidden && ackRow && ackRow.hidden;
        if (fatal) {
          var warningText = document.getElementById('gpu-warning-text');
          postFailed(new Error(warningText ? warningText.textContent : 'This browser does not support WebGPU.'));
          return;
        }
        readySent = true;
        postToHost({
          type: 'blender:ready',
          version: CONTRACT_VERSION,
          appVersion: APP_VERSION,
        });
      }, 250);
    }
  }

  function installUiWatchers() {
    var observer = new MutationObserver(function () {
      if (hostMode) checkAssetsReady();
    });
    observer.observe(document.documentElement, {
      subtree: true,
      attributes: true,
      attributeFilter: ['data-phase', 'hidden', 'disabled'],
    });
    // A software-renderer user ticking the acknowledgement unlocks Launch;
    // when a file was handed over, start it without a second click.
    var ack = document.getElementById('gpu-ack');
    if (ack) {
      ack.addEventListener('change', function () {
        if (hostMode && ack.checked) {
          if (initialName) window.__BARGS = fileData.has(initialName) ? [MOUNT_POINT + '/' + initialName] : [];
          setTimeout(launchIfReady, 0);
        }
      });
    }
    var button = document.getElementById('start-btn');
    if (button) {
      button.addEventListener('click', function () {
        launched = true;
      }, true);
    }
    // Editing signals for the host's unsaved-changes flag and autosave.
    document.addEventListener('keydown', function (event) {
      if (!hostMode || syntheticSave || !runtimeReady) return;
      if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key && event.key.toLowerCase() === 's') return;
      markDirtyFromInput();
    }, true);
    document.addEventListener('pointerdown', function (event) {
      if (!hostMode || !runtimeReady) return;
      lastPointer = { x: event.clientX, y: event.clientY };
    }, true);
    document.addEventListener('pointermove', function (event) {
      if (!hostMode || !runtimeReady || !lastPointer) return;
      if (Math.abs(event.clientX - lastPointer.x) + Math.abs(event.clientY - lastPointer.y) > 8) {
        lastPointer = event;
        markDirtyFromInput();
      }
    }, true);
    document.addEventListener('pointerup', function () {
      lastPointer = null;
    }, true);
    if (hostMode) checkAssetsReady();
  }

  if (hostMode) {
    window.addEventListener('message', onMessage);
    window.addEventListener('DOMContentLoaded', installUiWatchers);
    if (document.readyState !== 'loading') installUiWatchers();
  }

  window.blender = {
    version: APP_VERSION,
    execute: function (command, commandParams) {
      var args = commandParams || {};
      if (command === 'file.save') return requestSave();
      if (command === 'file.open') {
        if (window.__blenderFileOpenHook) return Promise.resolve(window.__blenderFileOpenHook());
        return Promise.resolve({ ok: false });
      }
      if (command === 'doc.inspect') {
        return Promise.resolve({ name: currentName, dirty: dirty, launched: launched });
      }
      return Promise.reject(new Error('unsupported command: ' + command));
    },
    request: function (method, requestParams) {
      return window.blender.execute(method, requestParams);
    },
  };

  // Expose a small test/debug surface of the bridge state without affecting
  // the Blender runtime itself.
  window.__linchangeBlender = {
    hostMode: hostMode,
    provider: provider,
    get state() {
      return {
        name: currentName,
        initialName: initialName,
        dirty: dirty,
        ready: readySent,
        runtimeReady: runtimeReady,
        providerMounted: providerMounted,
        launched: launched,
      };
    },
  };
})();
