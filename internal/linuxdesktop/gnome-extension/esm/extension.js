// WinSentinel Activity (GNOME Shell 45 and later).
//
// On a Wayland session only GNOME Shell knows which window has focus. This
// extension lets the WinSentinel agent ask for it over D-Bus: it exports
// com.winsentinel.ActiveWindow.Get() on GNOME Shell's own session-bus
// connection (org.gnome.Shell), answering the focused window's title, pid and
// WM_CLASS. It sends nothing anywhere by itself.

import Gio from 'gi://Gio';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';

const OBJECT_PATH = '/com/winsentinel/ActiveWindow';
const INTERFACE = `
<node>
  <interface name="com.winsentinel.ActiveWindow">
    <method name="Get">
      <arg type="s" direction="out" name="title"/>
      <arg type="u" direction="out" name="pid"/>
      <arg type="s" direction="out" name="wmClass"/>
    </method>
  </interface>
</node>`;

function focusedWindow() {
    const w = global.display.focus_window;
    if (!w)
        return ['', 0, ''];
    const pid = w.get_pid();
    return [w.get_title() ?? '', pid > 0 ? pid : 0, w.get_wm_class() ?? ''];
}

export default class WinSentinelExtension extends Extension {
    enable() {
        this._service = Gio.DBusExportedObject.wrapJSObject(INTERFACE, {Get: focusedWindow});
        this._service.export(Gio.DBus.session, OBJECT_PATH);
    }

    disable() {
        this._service?.unexport();
        this._service = null;
    }
}
