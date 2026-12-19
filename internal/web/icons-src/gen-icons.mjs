// Run "make icons" after changing the SVG. Only regeneration needs gdk-pixbuf-thumbnailer.
import { execFileSync } from 'node:child_process';
import { mkdtempDisposableSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';

const icons = resolve(import.meta.dirname, '../static/icons');
const res = resolve(import.meta.dirname, '../../../android/app/src/main/res');
const svg = readFileSync(resolve(icons, 'icon.svg'), 'utf8');
const paths = [...svg.matchAll(/<path\b[^>]*\bd="([^"]+)"/g)].map(match => match[1]);
const stops = [...svg.matchAll(/stop-color="(#[\da-f]{6})"/gi)].map(match => match[1]);
if (paths.length !== 2 || stops.length !== 5 || !svg.includes('<g id="mark">') || !svg.includes(' rx="31"')) {
  throw new Error('Expected two chevrons, a rounded tile and five gradient stops in icon.svg');
}
const [blue, cobalt, violet, cyan, mint] = stops;

function png(name, size, input) {
  using tmp = mkdtempDisposableSync(resolve(tmpdir(), 'srcode-icons-'));
  const source = resolve(tmp.path, 'icon.svg');
  writeFileSync(source, input);
  execFileSync('gdk-pixbuf-thumbnailer', ['-s', String(size), source, resolve(icons, name)], { stdio: 'inherit' });
}

for (const size of [192, 512]) png(`icon-${size}.png`, size, svg);
// iOS applies its own corners. PWA masks also need the mark inside an 80% diameter circle.
const square = svg.replace(' rx="31"', '');
png('apple-touch-icon.png', 180, square);
png('icon-maskable-512.png', 512, square.replace('<g id="mark">', '<g transform="translate(8 8) scale(.875)">'));

function android(file, xml) {
  writeFileSync(resolve(res, file), `<?xml version="1.0" encoding="utf-8"?>
<!-- Generated from internal/web/static/icons/icon.svg by make icons. -->
${xml}
`);
}

// Use a single flat icon on launchers without adaptive icon support.
android('drawable/ic_launcher.xml', `<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="48dp" android:height="48dp"
    android:viewportWidth="128" android:viewportHeight="128">
    <path android:fillColor="${cobalt}"
        android:pathData="M31 0H97Q128 0 128 31V97Q128 128 97 128H31Q0 128 0 97V31Q0 0 31 0Z" />
    <path android:fillColor="#FFFFFF" android:pathData="${paths[0]}" />
    <path android:fillColor="${mint}" android:pathData="${paths[1]}" />
</vector>`);

// Center the 128-unit SVG in the safe 66dp of Android's adaptive 108dp layer.
android('drawable-v26/ic_launcher_foreground.xml', `<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="108dp" android:height="108dp"
    android:viewportWidth="208" android:viewportHeight="208">
    <group android:translateX="40" android:translateY="40">
        <path android:fillColor="#FFFFFF" android:pathData="${paths[0]}" />
        <path android:fillColor="@color/launcher_mint" android:pathData="${paths[1]}" />
    </group>
</vector>`);

android('color-v26/launcher_mint.xml', `<gradient xmlns:android="http://schemas.android.com/apk/res/android"
    android:startX="109" android:startY="54"
    android:endX="46" android:endY="92.25"
    android:startColor="${cyan}" android:endColor="${mint}" />`);

android('drawable-v26/ic_launcher_background.xml', `<shape xmlns:android="http://schemas.android.com/apk/res/android" android:shape="rectangle">
    <gradient
        android:angle="315"
        android:startColor="${blue}"
        android:centerColor="${cobalt}"
        android:endColor="${violet}" />
</shape>`);
