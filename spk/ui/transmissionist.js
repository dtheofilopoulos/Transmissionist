// Transmissionist in the DSM main menu: opens its settings page in a new
// browser tab, on the same NAS address DSM was opened with, so the settings
// (not Transmissionic) open whatever address and protocol DSM uses. The
// small window stays only if the browser blocked the new tab, with a link.
Ext.ns("SYNO.SDS.Transmissionist");

SYNO.SDS.Transmissionist.url = function () {
    var port = "9092";
    try {
        var x = new XMLHttpRequest();
        x.open("GET", "/webman/3rdparty/Transmissionist/port.txt?" + Date.now(), false);
        x.send(null);
        if (x.status === 200 && /^\d{2,5}$/.test(x.responseText.trim())) { port = x.responseText.trim(); }
    } catch (e) {}
    var host = window.location.hostname;
    // By IP address or a local name the certificate doesn't cover: http,
    // which needs no sign-in at home anyway. By name: the same as DSM.
    var local = /^[0-9.]+$/.test(host) || host.indexOf(":") >= 0 || host.indexOf(".") < 0 || /\.(local|lan|home|internal)$/.test(host);
    var proto = local ? "http:" : window.location.protocol;
    if (host.indexOf(":") >= 0) { host = "[" + host + "]"; }
    return proto + "//" + host + ":" + port + "/transmissionist/";
};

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
        var url = SYNO.SDS.Transmissionist.url();
        var tab = null;
        try {
            tab = window.open(url, "_blank");
            if (tab) { tab.opener = null; }
        } catch (e) {}
        var opened = !!tab;
        config = Ext.apply({
            resizable: false,
            maximizable: false,
            width: 420,
            height: 170,
            layout: "fit",
            items: [{
                xtype: "box",
                autoEl: {
                    tag: "div",
                    style: "padding:24px;font:14px/1.5 sans-serif",
                    html: "Transmissionist's settings open in a new tab.<br><br><a href=\"" + Ext.util.Format.htmlEncode(url) +
                        "\" target=\"_blank\" rel=\"noopener\" style=\"font-weight:600\">Open Transmissionist</a>"
                }
            }]
        }, config);
        this.callParent([config]);
        if (opened) {
            this.on("afterrender", function () { this.close(); }, this, { delay: 50 });
        }
    }
});
