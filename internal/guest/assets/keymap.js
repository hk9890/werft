// Prints which keys type each character of ARGV[0] on the keyboard layout of
// the running desktop session, one line per character:
//
//   <code point> <key>... | <key>...
//
// A key is <X keycode>,<layout>,<shift level>. The keys after the bar type
// the dead key that gives the character with a space after it.
imports.gi.versions.Gtk = '4.0';
imports.gi.versions.Gdk = '4.0';
const { Gdk, Gtk } = imports.gi;

const DEAD = { '^': 'dead_circumflex', '`': 'dead_grave', '~': 'dead_tilde' };

Gtk.init();
const display = Gdk.Display.get_default();
// Without a round trip to the compositor, GDK answers for a US layout.
display.sync();

function keys(keyval) {
    const [, found] = display.map_keyval(keyval);
    return found.map(k => [k.keycode, k.group, k.level].join(',')).join(' ');
}

for (const c of ARGV[0]) {
    const dead = c in DEAD ? keys(Gdk.keyval_from_name(DEAD[c])) : '';
    print(`${c.codePointAt(0)} ${keys(Gdk.unicode_to_keyval(c.codePointAt(0)))} | ${dead}`);
}
