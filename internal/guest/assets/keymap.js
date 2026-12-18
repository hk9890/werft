// Prints which keys type each character of ARGV[0], code points joined by
// commas, on the keyboard layout of the running desktop session, one line per
// character:
//
//   <code point> <key>... | <key>...
//
// A key is <X keycode>,<layout>,<shift level>. The keys after the bar type
// the dead key that gives the character with a space after it. Without GTK 4
// it exits with 127, as the shell does for a program that is not installed.
imports.gi.versions.Gtk = '4.0';
imports.gi.versions.Gdk = '4.0';
let Gdk, Gtk;
try {
    ({ Gdk, Gtk } = imports.gi);
} catch (e) {
    printerr(e.message);
    imports.system.exit(127);
}

const DEAD = { '^': 'dead_circumflex', '`': 'dead_grave', '~': 'dead_tilde' };

Gtk.init();
const display = Gdk.Display.get_default();
// Without a round trip to the compositor, GDK answers for a US layout.
display.sync();

function keys(keyval) {
    const [, found] = display.map_keyval(keyval);
    return found.map(k => [k.keycode, k.group, k.level].join(',')).join(' ');
}

for (const c of ARGV[0].split(',').map(p => String.fromCodePoint(Number(p)))) {
    const dead = c in DEAD ? keys(Gdk.keyval_from_name(DEAD[c])) : '';
    print(`${c.codePointAt(0)} ${keys(Gdk.unicode_to_keyval(c.codePointAt(0)))} | ${dead}`);
}
