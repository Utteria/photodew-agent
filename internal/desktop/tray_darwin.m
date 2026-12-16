// SPDX-License-Identifier: MIT
#import <Cocoa/Cocoa.h>

extern void pdTrayOnShow(void);
extern void pdTrayOnRescan(void);
extern void pdTrayOnOpenWeb(void);
extern void pdTrayOnQuit(void);

@class PDTrayDelegate;

static NSStatusItem *gStatusItem = nil;
static PDTrayDelegate *gTrayDelegate = nil;
static NSMenu *gTrayMenu = nil;
static NSMenuItem *gStatusMenuItem = nil;
static NSMenuItem *gShowMenuItem = nil;
static NSMenuItem *gRescanMenuItem = nil;
static NSMenuItem *gWebMenuItem = nil;
static NSMenuItem *gQuitMenuItem = nil;

@interface PDTrayDelegate : NSObject <NSMenuDelegate>
@end

@implementation PDTrayDelegate
- (void)onTrayClick:(id)sender {
  (void)sender;
  if (gStatusItem == nil || gTrayMenu == nil) {
    return;
  }
  gStatusItem.menu = gTrayMenu;
  [gStatusItem.button performClick:nil];
}
- (void)menuDidClose:(NSMenu *)menu {
  (void)menu;
  if (gStatusItem != nil) {
    gStatusItem.menu = nil;
  }
}
- (void)onShow:(id)sender {
  (void)sender;
  [NSApp activateIgnoringOtherApps:YES];
  pdTrayOnShow();
}
- (void)onRescan:(id)sender {
  (void)sender;
  pdTrayOnRescan();
}
- (void)onOpenWeb:(id)sender {
  (void)sender;
  pdTrayOnOpenWeb();
}
- (void)onQuit:(id)sender {
  (void)sender;
  pdTrayOnQuit();
}
@end

void pdTrayStart(
    const void *iconBytes,
    int iconLen,
    const char *statusText,
    const char *openWindowText,
    const char *rescanText,
    const char *openEditorText,
    const char *quitText) {
  NSData *iconData = nil;
  if (iconBytes != NULL && iconLen > 0) {
    iconData = [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen];
  }
  NSString *status = statusText ? [NSString stringWithUTF8String:statusText] : @"PhotoDew Agent";
  NSString *openWin = openWindowText ? [NSString stringWithUTF8String:openWindowText] : @"Open PhotoDew Agent";
  NSString *rescan = rescanText ? [NSString stringWithUTF8String:rescanText] : @"Rescan Local Fonts";
  NSString *openEd = openEditorText ? [NSString stringWithUTF8String:openEditorText] : @"Open PhotoDew Editor";
  NSString *quit = quitText ? [NSString stringWithUTF8String:quitText] : @"Quit PhotoDew Agent";

  dispatch_async(dispatch_get_main_queue(), ^{
    // Pure menu-bar companion app: never occupy a Dock icon on macOS.
    [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
    if (gStatusItem != nil) {
      return;
    }
    gTrayDelegate = [[PDTrayDelegate alloc] init];
    gStatusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    gStatusItem.visible = YES;
    NSStatusBarButton *btn = gStatusItem.button;
    if (btn != nil) {
      if (iconData != nil) {
        NSImage *img = [[NSImage alloc] initWithData:iconData];
        [img setSize:NSMakeSize(18.0, 18.0)];
        [img setTemplate:NO];
        btn.image = img;
        btn.imagePosition = NSImageOnly;
      } else {
        btn.title = @"PD";
      }
      btn.toolTip = @"PhotoDew Agent";
      btn.target = gTrayDelegate;
      btn.action = @selector(onTrayClick:);
      [btn sendActionOn:(NSEventMaskLeftMouseUp | NSEventMaskRightMouseUp)];
    }

    NSMenu *menu = [[NSMenu alloc] initWithTitle:@"PhotoDew Agent"];
    menu.delegate = gTrayDelegate;

    gStatusMenuItem = [[NSMenuItem alloc] initWithTitle:status action:nil keyEquivalent:@""];
    [gStatusMenuItem setEnabled:NO];
    [menu addItem:gStatusMenuItem];
    [menu addItem:[NSMenuItem separatorItem]];

    gShowMenuItem = [[NSMenuItem alloc] initWithTitle:openWin action:@selector(onShow:) keyEquivalent:@"o"];
    gShowMenuItem.target = gTrayDelegate;
    [menu addItem:gShowMenuItem];

    gRescanMenuItem = [[NSMenuItem alloc] initWithTitle:rescan action:@selector(onRescan:) keyEquivalent:@"r"];
    gRescanMenuItem.target = gTrayDelegate;
    [menu addItem:gRescanMenuItem];

    gWebMenuItem = [[NSMenuItem alloc] initWithTitle:openEd action:@selector(onOpenWeb:) keyEquivalent:@""];
    gWebMenuItem.target = gTrayDelegate;
    [menu addItem:gWebMenuItem];

    [menu addItem:[NSMenuItem separatorItem]];

    gQuitMenuItem = [[NSMenuItem alloc] initWithTitle:quit action:@selector(onQuit:) keyEquivalent:@"q"];
    gQuitMenuItem.target = gTrayDelegate;
    [menu addItem:gQuitMenuItem];

    gTrayMenu = menu;
  });
}

void pdTrayUpdateLabels(
    const char *statusText,
    const char *openWindowText,
    const char *rescanText,
    const char *openEditorText,
    const char *quitText) {
  NSString *status = statusText ? [NSString stringWithUTF8String:statusText] : nil;
  NSString *openWin = openWindowText ? [NSString stringWithUTF8String:openWindowText] : nil;
  NSString *rescan = rescanText ? [NSString stringWithUTF8String:rescanText] : nil;
  NSString *openEd = openEditorText ? [NSString stringWithUTF8String:openEditorText] : nil;
  NSString *quit = quitText ? [NSString stringWithUTF8String:quitText] : nil;

  dispatch_async(dispatch_get_main_queue(), ^{
    if (gStatusMenuItem != nil && status != nil) gStatusMenuItem.title = status;
    if (gShowMenuItem != nil && openWin != nil) gShowMenuItem.title = openWin;
    if (gRescanMenuItem != nil && rescan != nil) gRescanMenuItem.title = rescan;
    if (gWebMenuItem != nil && openEd != nil) gWebMenuItem.title = openEd;
    if (gQuitMenuItem != nil && quit != nil) gQuitMenuItem.title = quit;
  });
}

void pdTrayStop(void) {
  dispatch_async(dispatch_get_main_queue(), ^{
    if (gStatusItem != nil) {
      [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
      gStatusItem = nil;
    }
    gStatusMenuItem = nil;
    gShowMenuItem = nil;
    gRescanMenuItem = nil;
    gWebMenuItem = nil;
    gQuitMenuItem = nil;
    gTrayMenu = nil;
    gTrayDelegate = nil;
  });
}
