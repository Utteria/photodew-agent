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

@interface PDTrayDelegate : NSObject
@end

@implementation PDTrayDelegate
- (void)onTrayClick:(id)sender {
  NSStatusBarButton *btn = [sender isKindOfClass:[NSStatusBarButton class]]
      ? (NSStatusBarButton *)sender
      : gStatusItem.button;
  if (btn == nil || gTrayMenu == nil) {
    return;
  }
  [gTrayMenu popUpMenuPositioningItem:nil
                           atLocation:NSMakePoint(0, NSHeight(btn.bounds) + 4)
                               inView:btn];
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

void pdTrayStart(const void *iconBytes, int iconLen, const char *statusText) {
  NSData *iconData = nil;
  if (iconBytes != NULL && iconLen > 0) {
    iconData = [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen];
  }
  NSString *status = statusText ? [NSString stringWithUTF8String:statusText] : @"PhotoDew Agent";

  dispatch_async(dispatch_get_main_queue(), ^{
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

    NSMenuItem *statusItem = [[NSMenuItem alloc] initWithTitle:status action:nil keyEquivalent:@""];
    [statusItem setEnabled:NO];
    [menu addItem:statusItem];
    [menu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *showItem = [[NSMenuItem alloc] initWithTitle:@"打开主窗口" action:@selector(onShow:) keyEquivalent:@"o"];
    showItem.target = gTrayDelegate;
    [menu addItem:showItem];

    NSMenuItem *rescanItem = [[NSMenuItem alloc] initWithTitle:@"重新扫描本机字体" action:@selector(onRescan:) keyEquivalent:@"r"];
    rescanItem.target = gTrayDelegate;
    [menu addItem:rescanItem];

    NSMenuItem *webItem = [[NSMenuItem alloc] initWithTitle:@"打开 PhotoDew 编辑器" action:@selector(onOpenWeb:) keyEquivalent:@""];
    webItem.target = gTrayDelegate;
    [menu addItem:webItem];

    [menu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"退出 PhotoDew Agent" action:@selector(onQuit:) keyEquivalent:@"q"];
    quitItem.target = gTrayDelegate;
    [menu addItem:quitItem];

    gTrayMenu = menu;
  });
}

void pdTrayStop(void) {
  dispatch_async(dispatch_get_main_queue(), ^{
    if (gStatusItem != nil) {
      [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
      gStatusItem = nil;
    }
    gTrayMenu = nil;
    gTrayDelegate = nil;
  });
}
