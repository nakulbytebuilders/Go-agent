// WinSentinel Activity (GNOME Shell 40 to 44, e.g. Ubuntu 22.04).
//
// Same as the GNOME 45+ version, in the pre-45 extension format: exports
// com.winsentinel.ActiveWindow.Get() on GNOME Shell's session-bus connection
// so the WinSentinel agent can ask which window has focus on Wayland.

const {Gio} = imports.gi;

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
    return [w.get_title() || '', pid > 0 ? pid : 0, w.get_wm_class() || ''];
}

class WinSentinelExtension {
    enable() {
        this._service = Gio.DBusExportedObject.wrapJSObject(INTERFACE, {Get: focusedWindow});
        this._service.export(Gio.DBus.session, OBJECT_PATH);
    }

    disable() {
        if (this._service)
            this._service.unexport();
        this._service = null;
    }
}

// eslint-disable-next-line no-unused-vars
function init() {
    return new WinSentinelExtension();
}
