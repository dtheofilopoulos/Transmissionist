// Transmissionist in the DSM main menu: its settings in a DSM window, like
// other packages. The page is served by DSM (index.html); its requests go
// through index.cgi, which checks the DSM sign-in.
Ext.ns("SYNO.SDS.Transmissionist");

Ext.define("SYNO.SDS.Transmissionist.Instance", {
    extend: "SYNO.SDS.AppInstance",
    appWindowName: "SYNO.SDS.Transmissionist.Window",
    constructor: function () {
        this.callParent(arguments);
    }
});

Ext.define("SYNO.SDS.Transmissionist.Window", {
    extend: "SYNO.SDS.AppWindow",
    constructor: function (config) {
        var token = "";
        try { token = SYNO.SDS.Session.SynoToken || ""; } catch (e) {}
        var src = "/webman/3rdparty/Transmissionist/index.html#t=" + encodeURIComponent(token);
        config = Ext.apply({
            resizable: true,
            maximizable: true,
            minimizable: true,
            width: 820,
            height: 720,
            minWidth: 400,
            minHeight: 360,
            layout: "fit",
            items: [{
                xtype: "box",
                autoEl: { tag: "iframe", src: src, frameborder: 0, style: "width:100%;height:100%;border:0;display:block" }
            }]
        }, config);
        this.callParent([config]);
    }
});
