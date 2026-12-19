package com.uiautodev.a11y;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.content.res.Resources;
import android.graphics.Rect;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.Build;
import android.os.Looper;
import android.util.DisplayMetrics;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import java.io.OutputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/**
 * Persistent UI-tree dumper backed by the accessibility APIs.
 *
 * A single UiAutomation connection is kept open for the lifetime of the
 * process, so every dump only pays the tree traversal instead of the JVM and
 * accessibility connection startup cost. The process listens on an abstract
 * UNIX socket and answers each connection with one uiautomator-compatible
 * {@code <hierarchy>} document containing every window on the default display.
 *
 * Usage:
 *   app_process -Djava.class.path=<jar> /data/local/tmp \
 *       com.uiautodev.a11y.Main uiautodev_a11y
 */
public final class Main {
    private static final String DEFAULT_SOCKET = "uiautodev_a11y";
    private static final int FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES = 0x00000001;
    private static final int MAX_DEPTH = 100;
    private static final int MAX_NODES = 20000;

    private static UiAutomation automation;
    private static int nodeBudget;

    public static void main(String[] args) {
        String socketName = args.length > 0 && !args[0].isEmpty() ? args[0] : DEFAULT_SOCKET;
        try {
            prepareLooper();
            automation = connectAutomation();
            LocalServerSocket server = new LocalServerSocket(socketName);
            System.out.println("uiautodev a11y helper listening on " + socketName);
            while (true) {
                LocalSocket client = null;
                try {
                    client = server.accept();
                    byte[] xml = dumpSafely();
                    OutputStream out = client.getOutputStream();
                    out.write(xml);
                    out.flush();
                } catch (Throwable t) {
                    System.out.println("uiautodev a11y request failed: " + t);
                } finally {
                    if (client != null) {
                        try {
                            client.close();
                        } catch (Throwable ignored) {
                        }
                    }
                }
            }
        } catch (Throwable t) {
            System.out.println("uiautodev a11y helper fatal: " + t);
            t.printStackTrace(System.out);
            System.exit(1);
        }
    }

    private static void prepareLooper() {
        try {
            Looper.prepareMainLooper();
        } catch (IllegalStateException ignored) {
            // Another caller already prepared the main looper.
        }
    }

    /**
     * Builds a UiAutomation directly from its shell-side connection object.
     * Instrumentation is not available in an app_process, but the hidden
     * constructor and connect() are exactly what Instrumentation uses.
     */
    private static UiAutomation connectAutomation() throws Exception {
        Class<?> connectionInterface = Class.forName("android.app.IUiAutomationConnection");
        Class<?> connectionClass = Class.forName("android.app.UiAutomationConnection");
        Object connection = connectionClass.getConstructor().newInstance();
        Constructor<UiAutomation> constructor =
                UiAutomation.class.getConstructor(Looper.class, connectionInterface);
        UiAutomation uiAutomation = constructor.newInstance(Looper.getMainLooper(), connection);
        Method connect = UiAutomation.class.getMethod("connect", int.class);
        connect.invoke(uiAutomation, FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        automation = uiAutomation;
        enableInteractiveWindows();
        return uiAutomation;
    }

    /**
     * UiAutomation.getWindows() returns an empty list until the service info
     * asks for interactive windows. uiautomator dump --windows does the same
     * before reading the hierarchy.
     */
    private static void enableInteractiveWindows() {
        try {
            AccessibilityServiceInfo info = automation.getServiceInfo();
            if (info == null) {
                System.out.println("uiautodev a11y service info is null");
                return;
            }
            info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS;
            automation.setServiceInfo(info);
        } catch (Throwable t) {
            System.out.println("uiautodev a11y could not enable interactive windows: " + t);
        }
    }

    private static void reconnectAutomation() throws Exception {
        try {
            if (automation != null) {
                Method disconnect = UiAutomation.class.getMethod("disconnect");
                disconnect.invoke(automation);
            }
        } catch (Throwable ignored) {
        }
        automation = connectAutomation();
    }

    private static byte[] dumpSafely() {
        try {
            return dump().getBytes(StandardCharsets.UTF_8);
        } catch (IllegalStateException e) {
            // The accessibility connection is usually what gets torn down when
            // another UiAutomation (for example a uiautomator dump) takes over.
            try {
                reconnectAutomation();
                return dump().getBytes(StandardCharsets.UTF_8);
            } catch (Throwable retry) {
                return ("ERROR: " + retry).getBytes(StandardCharsets.UTF_8);
            }
        } catch (Throwable t) {
            return ("ERROR: " + t).getBytes(StandardCharsets.UTF_8);
        }
    }

    private static String dump() {
        List<AccessibilityWindowInfo> windows = automation.getWindows();
        int[] size = screenSize(windows);
        nodeBudget = MAX_NODES;

        StringBuilder sb = new StringBuilder(64 * 1024);
        sb.append("<?xml version='1.0' encoding='utf-8' standalone='yes' ?>");
        sb.append("<hierarchy rotation=\"0\"");
        attr(sb, "width", String.valueOf(size[0]));
        attr(sb, "height", String.valueOf(size[1]));
        sb.append('>');

        // getWindows() returns topmost first; emit bottom-to-top so the
        // document order matches the existing uiautomator --windows output.
        for (int i = windows.size() - 1; i >= 0; i--) {
            appendWindow(sb, windows.get(i), i);
        }
        sb.append("</hierarchy>");
        return sb.toString();
    }

    private static int[] screenSize(List<AccessibilityWindowInfo> windows) {
        int width = 0;
        int height = 0;
        try {
            DisplayMetrics metrics = Resources.getSystem().getDisplayMetrics();
            width = metrics.widthPixels;
            height = metrics.heightPixels;
        } catch (Throwable ignored) {
        }
        Rect bounds = new Rect();
        for (AccessibilityWindowInfo window : windows) {
            window.getBoundsInScreen(bounds);
            width = Math.max(width, bounds.right);
            height = Math.max(height, bounds.bottom);
        }
        return new int[]{width, height};
    }

    private static void appendWindow(StringBuilder sb, AccessibilityWindowInfo window, int index) {
        Rect bounds = new Rect();
        window.getBoundsInScreen(bounds);

        sb.append("<node");
        attr(sb, "index", String.valueOf(index));
        attr(sb, "window-id", String.valueOf(window.getId()));
        attr(sb, "window-type", windowType(window.getType()));
        attr(sb, "window-layer", String.valueOf(window.getLayer()));
        if (Build.VERSION.SDK_INT >= 24) {
            attr(sb, "window-title", safe(window.getTitle()));
        }
        attr(sb, "active", String.valueOf(window.isActive()));
        attr(sb, "focused", String.valueOf(window.isFocused()));
        attr(sb, "accessibility-focused", String.valueOf(window.isAccessibilityFocused()));
        attr(sb, "visible-to-user", "true");
        attr(sb, "bounds", bounds(bounds));

        AccessibilityNodeInfo root = null;
        try {
            root = window.getRoot();
        } catch (Throwable ignored) {
        }
        if (root == null) {
            sb.append("/>");
            return;
        }
        sb.append('>');
        appendNode(sb, root, 0, window.getId(), 0, new HashSet<Integer>());
        sb.append("</node>");
    }

    private static void appendNode(
            StringBuilder sb,
            AccessibilityNodeInfo node,
            int index,
            int windowId,
            int depth,
            Set<Integer> seen) {
        if (depth > MAX_DEPTH || nodeBudget <= 0 || !seen.add(node.hashCode())) {
            return;
        }
        nodeBudget--;

        Rect bounds = new Rect();
        try {
            node.getBoundsInScreen(bounds);
        } catch (Throwable ignored) {
        }

        sb.append("<node");
        attr(sb, "index", String.valueOf(index));
        attr(sb, "text", safe(node.getText()));
        attr(sb, "resource-id", safe(node.getViewIdResourceName()));
        attr(sb, "class", safe(node.getClassName()));
        attr(sb, "package", safe(node.getPackageName()));
        attr(sb, "content-desc", safe(node.getContentDescription()));
        attr(sb, "checkable", String.valueOf(node.isCheckable()));
        attr(sb, "checked", String.valueOf(node.isChecked()));
        attr(sb, "clickable", String.valueOf(node.isClickable()));
        attr(sb, "enabled", String.valueOf(node.isEnabled()));
        attr(sb, "focusable", String.valueOf(node.isFocusable()));
        attr(sb, "focused", String.valueOf(node.isFocused()));
        attr(sb, "scrollable", String.valueOf(node.isScrollable()));
        attr(sb, "long-clickable", String.valueOf(node.isLongClickable()));
        attr(sb, "password", String.valueOf(node.isPassword()));
        attr(sb, "selected", String.valueOf(node.isSelected()));
        attr(sb, "visible-to-user", String.valueOf(node.isVisibleToUser()));
        attr(sb, "window-id", String.valueOf(windowId));
        if (Build.VERSION.SDK_INT >= 24) {
            attr(sb, "drawing-order", String.valueOf(node.getDrawingOrder()));
        }
        if (Build.VERSION.SDK_INT >= 28) {
            attr(sb, "hint-text", safe(node.getHintText()));
            attr(sb, "tooltip-text", safe(node.getTooltipText()));
        }
        attr(sb, "bounds", bounds(bounds));

        int childCount = 0;
        try {
            childCount = node.getChildCount();
        } catch (Throwable ignored) {
        }
        if (childCount == 0) {
            sb.append("/>");
            return;
        }
        sb.append('>');
        for (int i = 0; i < childCount; i++) {
            AccessibilityNodeInfo child = null;
            try {
                child = node.getChild(i);
            } catch (Throwable ignored) {
            }
            if (child != null) {
                appendNode(sb, child, i, windowId, depth + 1, seen);
            }
        }
        sb.append("</node>");
    }

    private static String windowType(int type) {
        switch (type) {
            case AccessibilityWindowInfo.TYPE_APPLICATION:
                return "application";
            case AccessibilityWindowInfo.TYPE_INPUT_METHOD:
                return "input-method";
            case AccessibilityWindowInfo.TYPE_SYSTEM:
                return "system";
            case AccessibilityWindowInfo.TYPE_ACCESSIBILITY_OVERLAY:
                return "accessibility-overlay";
            case AccessibilityWindowInfo.TYPE_SPLIT_SCREEN_DIVIDER:
                return "split-screen-divider";
            default:
                return "unknown";
        }
    }

    private static String safe(CharSequence value) {
        return value == null ? "" : stripInvalidXMLChars(value);
    }

    /**
     * Removes characters that XML 1.0 cannot represent. Real app text contains
     * control characters and unpaired surrogates, and one of them would make
     * the whole dump unparseable.
     *
     * See androidx.test.uiautomator.AccessibilityNodeInfoDumper.
     */
    private static String stripInvalidXMLChars(CharSequence cs) {
        StringBuilder out = new StringBuilder(cs.length());
        for (int i = 0; i < cs.length(); i++) {
            char ch = cs.charAt(i);
            if ((ch >= 0x00 && ch <= 0x08)
                    || (ch >= 0x0B && ch <= 0x0C)
                    || (ch >= 0x0E && ch <= 0x1F)
                    || (ch >= 0x7F && ch <= 0x84)
                    || (ch >= 0x86 && ch <= 0x9F)
                    || (ch >= 0xD800 && ch <= 0xDFFF)
                    || (ch >= 0xFDD0 && ch <= 0xFDDF)
                    || (ch >= 0xFFFE && ch <= 0xFFFF)) {
                out.append('.');
            } else {
                out.append(ch);
            }
        }
        return out.toString();
    }

    private static String bounds(Rect rect) {
        return "[" + rect.left + "," + rect.top + "][" + rect.right + "," + rect.bottom + "]";
    }

    private static void attr(StringBuilder sb, String name, String value) {
        sb.append(' ').append(name).append("=\"");
        String text = value == null ? "" : value;
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            switch (c) {
                case '&':
                    sb.append("&amp;");
                    break;
                case '<':
                    sb.append("&lt;");
                    break;
                case '>':
                    sb.append("&gt;");
                    break;
                case '"':
                    sb.append("&quot;");
                    break;
                case '\'':
                    sb.append("&apos;");
                    break;
                case '\n':
                    sb.append("&#10;");
                    break;
                case '\r':
                    sb.append("&#13;");
                    break;
                case '\t':
                    sb.append("&#9;");
                    break;
                default:
                    sb.append(c);
            }
        }
        sb.append('"');
    }
}
