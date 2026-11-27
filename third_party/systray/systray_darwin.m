#import <Cocoa/Cocoa.h>
#include "systray.h"

#if __MAC_OS_X_VERSION_MIN_REQUIRED < 101400

    #ifndef NSControlStateValueOff
      #define NSControlStateValueOff NSOffState
    #endif

    #ifndef NSControlStateValueOn
      #define NSControlStateValueOn NSOnState
    #endif

#endif

@interface MenuItem : NSObject
{
  @public
    NSNumber* menuId;
    NSNumber* parentMenuId;
    NSString* title;
    NSString* tooltip;
    short disabled;
    short checked;
}
-(id) initWithId: (int)theMenuId
withParentMenuId: (int)theParentMenuId
       withTitle: (const char*)theTitle
     withTooltip: (const char*)theTooltip
    withDisabled: (short)theDisabled
     withChecked: (short)theChecked;
     @end
     @implementation MenuItem
     -(id) initWithId: (int)theMenuId
     withParentMenuId: (int)theParentMenuId
            withTitle: (const char*)theTitle
          withTooltip: (const char*)theTooltip
         withDisabled: (short)theDisabled
          withChecked: (short)theChecked
{
  menuId = [NSNumber numberWithInt:theMenuId];
  parentMenuId = [NSNumber numberWithInt:theParentMenuId];
  title = [[NSString alloc] initWithCString:theTitle
                                   encoding:NSUTF8StringEncoding];
  tooltip = [[NSString alloc] initWithCString:theTooltip
                                     encoding:NSUTF8StringEncoding];
  disabled = theDisabled;
  checked = theChecked;
  return self;
}
@end

// gChartViewWidth is how wide the last laid-out ChartView was allowed to be:
// the width of the menu-item row it sits in, less wherever AppKit put its left
// edge. A standard menu-item image can never reach the row's right edge — the
// menu reserves a trailing column for submenu arrows and key equivalents — so
// wide artwork is handed to a view instead, and the Go side re-renders it at
// the width this reports (see menuImageViewWidth). It is written on the main
// thread during layout and read from Go; a torn double would only cost one
// redraw at the wrong width, which the next layout corrects.
static double gChartViewWidth = 0;

// ChartView draws one image across a whole menu row.
@interface ChartView : NSView
@property (nonatomic, strong) NSImage* chart;
// tipSpecs are the hover regions in image coordinates (origin top-left), each
// @[x, y, w, h, text]; tipSize is the image size they are relative to. The
// view owns the strings: a tooltip rect's owner is not retained by AppKit,
// and an NSString owner answers with its own description, i.e. itself.
@property (nonatomic, strong) NSArray* tipSpecs;
@property (nonatomic) NSSize tipSize;
@end

@implementation ChartView
- (void) layoutTips {
  [self removeAllToolTips];
  if (self.tipSpecs == nil || self.tipSize.width <= 0 || self.tipSize.height <= 0) {
    return;
  }
  CGFloat sx = self.bounds.size.width / self.tipSize.width;
  CGFloat sy = self.bounds.size.height / self.tipSize.height;
  for (NSArray* spec in self.tipSpecs) {
    CGFloat x = [spec[0] doubleValue], y = [spec[1] doubleValue];
    CGFloat w = [spec[2] doubleValue], h = [spec[3] doubleValue];
    CGFloat vy = self.isFlipped ? y * sy : (self.tipSize.height - y - h) * sy;
    [self addToolTipRect:NSMakeRect(x * sx, vy, w * sx, h * sy) owner:spec[4] userData:NULL];
  }
}

- (void) drawRect:(NSRect)dirtyRect {
  if (self.chart == nil) {
    return;
  }
  [self.chart drawInRect:self.bounds
                fromRect:NSZeroRect
               operation:NSCompositingOperationSourceOver
                fraction:1.0];
}

- (void) measureRow {
  NSView* row = self.superview;
  double w = row != nil
    ? row.bounds.size.width - self.frame.origin.x
    : self.frame.size.width;
  if (w > 0) {
    gChartViewWidth = w;
  }
}

- (void) viewDidMoveToSuperview {
  [super viewDidMoveToSuperview];
  [self measureRow];
}

- (void) setFrameSize:(NSSize)newSize {
  [super setFrameSize:newSize];
  [self measureRow];
  [self layoutTips];
}
@end

@interface AppDelegate: NSObject <NSApplicationDelegate>
  - (void) add_or_update_menu_item:(MenuItem*) item;
  - (IBAction)menuHandler:(id)sender;
  @property (assign) IBOutlet NSWindow *window;
  @end

  @implementation AppDelegate
{
  NSStatusItem *statusItem;
  NSMenu *menu;
  NSCondition* cond;
  // Borderless click-through window centred on the status item, used to draw
  // animation that has to leave the icon's own rectangle (see showSparkOverlay).
  NSWindow *sparkWindow;
  NSImageView *sparkView;
}

@synthesize window = _window;

- (void)applicationDidFinishLaunching:(NSNotification *)aNotification
{
  self->statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
  self->menu = [[NSMenu alloc] init];
  [self->menu setAutoenablesItems: FALSE];
  [self->statusItem setMenu:self->menu];
  systray_ready();
}

- (void)applicationWillTerminate:(NSNotification *)aNotification
{
  systray_on_exit();
}

- (void)setIcon:(NSImage *)image {
  statusItem.button.image = image;
  [self updateTitleButtonStyle];
}

- (void)setTitle:(NSString *)title {
  statusItem.button.title = title;
  [self updateTitleButtonStyle];
}

-(void)updateTitleButtonStyle {
  if (statusItem.button.image != nil) {
    if ([statusItem.button.title length] == 0) {
      statusItem.button.imagePosition = NSImageOnly;
    } else {
      statusItem.button.imagePosition = NSImageLeft;
    }
  } else {
    statusItem.button.imagePosition = NSNoImage;
  }
}


// showSpark: args are @[image, width, height] in points. The window is centred
// on the status item and sits just above the menu bar, so whatever the image
// draws around the icon spills over the bar and the screen below it. It never
// takes focus or swallows clicks.
- (void)showSpark:(NSArray *)args {
  NSImage *image = [args objectAtIndex:0];
  CGFloat w = [[args objectAtIndex:1] doubleValue];
  CGFloat h = [[args objectAtIndex:2] doubleValue];
  NSWindow *host = statusItem.button.window;
  if (host == nil || !host.isVisible || w <= 0 || h <= 0) {
    [self hideSpark:nil]; // item hidden (notch overflow, Bartender, ...)
    return;
  }
  NSRect f = host.frame;
  NSRect r = NSMakeRect(NSMidX(f) - w / 2, NSMidY(f) - h / 2, w, h);
  if (self->sparkWindow == nil) {
    self->sparkWindow = [[NSWindow alloc] initWithContentRect:r
                                                    styleMask:NSWindowStyleMaskBorderless
                                                      backing:NSBackingStoreBuffered
                                                        defer:NO];
    [self->sparkWindow setOpaque:NO];
    [self->sparkWindow setBackgroundColor:[NSColor clearColor]];
    [self->sparkWindow setIgnoresMouseEvents:YES];
    [self->sparkWindow setLevel:NSStatusWindowLevel + 1];
    [self->sparkWindow setHidesOnDeactivate:NO];
    [self->sparkWindow setCollectionBehavior:
      NSWindowCollectionBehaviorCanJoinAllSpaces |
      NSWindowCollectionBehaviorStationary |
      NSWindowCollectionBehaviorFullScreenAuxiliary |
      NSWindowCollectionBehaviorIgnoresCycle];
    self->sparkView = [[NSImageView alloc] initWithFrame:NSMakeRect(0, 0, w, h)];
    [self->sparkView setImageScaling:NSImageScaleAxesIndependently];
    [self->sparkWindow setContentView:self->sparkView];
  }
  [self->sparkWindow setFrame:r display:NO];
  [self->sparkView setFrame:NSMakeRect(0, 0, w, h)];
  [image setSize:NSMakeSize(w, h)];
  self->sparkView.image = image;
  if (!self->sparkWindow.isVisible) {
    [self->sparkWindow orderFrontRegardless];
  }
}

- (void)hideSpark:(id)ignored {
  if (self->sparkWindow != nil && self->sparkWindow.isVisible) {
    [self->sparkWindow orderOut:nil];
  }
}

- (void)setTooltip:(NSString *)tooltip {
  statusItem.button.toolTip = tooltip;
}

- (IBAction)menuHandler:(id)sender
{
  NSNumber* menuId = [sender representedObject];
  systray_menu_item_selected(menuId.intValue);
}

- (void)add_or_update_menu_item:(MenuItem *)item {
  NSMenu *theMenu = self->menu;
  NSMenuItem *parentItem;
  if ([item->parentMenuId integerValue] > 0) {
    parentItem = find_menu_item(menu, item->parentMenuId);
    if (parentItem.hasSubmenu) {
      theMenu = parentItem.submenu;
    } else {
      theMenu = [[NSMenu alloc] init];
      [theMenu setAutoenablesItems:NO];
      [parentItem setSubmenu:theMenu];
    }
  }
  
  NSMenuItem *menuItem;
  menuItem = find_menu_item(theMenu, item->menuId);
  if (menuItem == NULL) {
    menuItem = [theMenu addItemWithTitle:item->title
                               action:@selector(menuHandler:)
                        keyEquivalent:@""];
    [menuItem setRepresentedObject:item->menuId];
  }
  [menuItem setTitle:item->title];
  [menuItem setTag:[item->menuId integerValue]];
  [menuItem setTarget:self];
  [menuItem setToolTip:item->tooltip];
  if (item->disabled == 1) {
    menuItem.enabled = FALSE;
  } else {
    menuItem.enabled = TRUE;
  }
  if (item->checked == 1) {
    menuItem.state = NSControlStateValueOn;
  } else {
    menuItem.state = NSControlStateValueOff;
  }
}

NSMenuItem *find_menu_item(NSMenu *ourMenu, NSNumber *menuId) {
  NSMenuItem *foundItem = [ourMenu itemWithTag:[menuId integerValue]];
  if (foundItem != NULL) {
    return foundItem;
  }
  NSArray *menu_items = ourMenu.itemArray;
  int i;
  for (i = 0; i < [menu_items count]; i++) {
    NSMenuItem *i_item = [menu_items objectAtIndex:i];
    if (i_item.hasSubmenu) {
      foundItem = find_menu_item(i_item.submenu, menuId);
      if (foundItem != NULL) {
        return foundItem;
      }
    }
  }

  return NULL;
};

- (void) add_separator:(NSNumber*) menuId
{
  [menu addItem: [NSMenuItem separatorItem]];
}

- (void) hide_menu_item:(NSNumber*) menuId
{
  NSMenuItem* menuItem = find_menu_item(menu, menuId);
  if (menuItem != NULL) {
    [menuItem setHidden:TRUE];
  }
}

- (void) setMenuItemIcon:(NSArray*)imageAndMenuId {
  NSImage* image = [imageAndMenuId objectAtIndex:0];
  NSNumber* menuId = [imageAndMenuId objectAtIndex:1];

  NSMenuItem* menuItem;
  menuItem = find_menu_item(menu, menuId);
  if (menuItem == NULL) {
    return;
  }
  menuItem.image = image;
}

- (void) setMenuItemImageView:(NSArray*)args {
  NSImage* image = [args objectAtIndex:0];
  NSNumber* menuId = [args objectAtIndex:1];
  CGFloat w = [[args objectAtIndex:2] doubleValue];
  CGFloat h = [[args objectAtIndex:3] doubleValue];

  NSMenuItem* menuItem = find_menu_item(menu, menuId);
  if (menuItem == NULL) {
    return;
  }
  ChartView* view = (ChartView*)menuItem.view;
  if (![view isKindOfClass:[ChartView class]]) {
    view = [[ChartView alloc] initWithFrame:NSMakeRect(0, 0, w, h)];
    view.autoresizingMask = NSViewWidthSizable;
    menuItem.image = nil; // the view draws it now; both would stack
    menuItem.view = view;
  }
  view.chart = image;
  NSRect frame = view.frame;
  if (fabs(frame.size.width - w) > 0.5 || fabs(frame.size.height - h) > 0.5) {
    [view setFrameSize:NSMakeSize(w, h)];
  }
  [view setNeedsDisplay:YES];
}

// setMenuItemImageTips: args are @[specs, menuId, width, height]. Applies to a
// row that already has a ChartView; set the image first.
- (void) setMenuItemImageTips:(NSArray*)args {
  NSMenuItem* menuItem = find_menu_item(menu, [args objectAtIndex:1]);
  if (menuItem == NULL) {
    return;
  }
  ChartView* view = (ChartView*)menuItem.view;
  if (![view isKindOfClass:[ChartView class]]) {
    return;
  }
  view.tipSpecs = [args objectAtIndex:0];
  view.tipSize = NSMakeSize([[args objectAtIndex:2] doubleValue], [[args objectAtIndex:3] doubleValue]);
  [view layoutTips];
}

- (void) show_menu_item:(NSNumber*) menuId
{
  NSMenuItem* menuItem = find_menu_item(menu, menuId);
  if (menuItem != NULL) {
    [menuItem setHidden:FALSE];
  }
}

- (void) quit
{
  [NSApp terminate:self];
}

@end

void registerSystray(void) {
  AppDelegate *delegate = [[AppDelegate alloc] init];
  [[NSApplication sharedApplication] setDelegate:delegate];
  // A workaround to avoid crashing on macOS versions before Catalina. Somehow
  // SIGSEGV would happen inside AppKit if [NSApp run] is called from a
  // different function, even if that function is called right after this.
  if (floor(NSAppKitVersionNumber) <= /*NSAppKitVersionNumber10_14*/ 1671){
    [NSApp run];
  }
}

int nativeLoop(void) {
  if (floor(NSAppKitVersionNumber) > /*NSAppKitVersionNumber10_14*/ 1671){
    [NSApp run];
  }
  return EXIT_SUCCESS;
}

void runInMainThread(SEL method, id object) {
  [(AppDelegate*)[NSApp delegate]
    performSelectorOnMainThread:method
                     withObject:object
                  waitUntilDone: YES];
}

// Menu-bar icon height in points; user-adjustable via setIconHeight. The Go
// side sets it on launch; 19 is the default.
static CGFloat gIconHeight = 19;

void setIconHeight(double h) {
  if (h > 0) {
    gIconHeight = (CGFloat)h;
  }
}

// These entry points are called from Go goroutines, which run on OS threads
// that have no autorelease pool in place. Without an explicit @autoreleasepool
// every autoreleased Cocoa temporary created here (NSData copies of the icon
// bytes, NSImage bitmap reps, NSNumber/NSString) leaks for the life of the
// process. setIcon is the worst offender: the blink loop calls it twice a
// second whenever the app is in an error/429 state, so the leaked NSData/NSImage
// temporaries climb into the gigabytes over a long session. Wrapping each body
// drains those temporaries as soon as the call returns.
void setIcon(const char* iconBytes, int length, bool template) {
  @autoreleasepool {
    NSData* buffer = [NSData dataWithBytes: iconBytes length:length];
    NSImage *image = [[NSImage alloc] initWithData:buffer];
    NSSize imageSize = [image size];
    CGFloat height = gIconHeight;
    CGFloat width = height;
    if (imageSize.height > 0) {
      width = MAX(height, height * imageSize.width / imageSize.height);
    }
    [image setSize:NSMakeSize(width, height)];
    image.template = template;
    runInMainThread(@selector(setIcon:), (id)image);
  }
}

// showSparkOverlay draws image bytes in a width x height point window centred on
// the menu-bar icon, above the menu bar. Call hideSparkOverlay when the
// animation is over — the window stays up until then.
void showSparkOverlay(const char* iconBytes, int length, double width, double height) {
  @autoreleasepool {
    NSData* buffer = [NSData dataWithBytes: iconBytes length:length];
    NSImage *image = [[NSImage alloc] initWithData:buffer];
    if (image == nil) {
      return;
    }
    runInMainThread(@selector(showSpark:),
                    (id)@[image, [NSNumber numberWithDouble:width], [NSNumber numberWithDouble:height]]);
  }
}

// mainScreenHeight is the height in points of the screen holding the menu bar,
// so callers can size an overlay against it.
double mainScreenHeight(void) {
  __block double h = 0;
  void (^read)(void) = ^{
    NSScreen *screen = [[NSScreen screens] firstObject];
    if (screen != nil) {
      h = screen.frame.size.height;
    }
  };
  if ([NSThread isMainThread]) {
    read();
  } else {
    dispatch_sync(dispatch_get_main_queue(), read);
  }
  return h;
}

// isDarkMode reports whether the system is drawing its menus dark, so callers
// can hand us images in a matching palette. Read from the user defaults rather
// than NSApp.effectiveAppearance: this is called from a background goroutine on
// every render, and NSUserDefaults is thread-safe while AppKit's appearance
// objects must be touched on the main thread.
bool isDarkMode(void) {
  @autoreleasepool {
    NSString *style = [[NSUserDefaults standardUserDefaults] stringForKey:@"AppleInterfaceStyle"];
    return style != nil &&
           [style rangeOfString:@"dark" options:NSCaseInsensitiveSearch].location != NSNotFound;
  }
}

void hideSparkOverlay(void) {
  @autoreleasepool {
    runInMainThread(@selector(hideSpark:), nil);
  }
}

void setMenuItemIcon(const char* iconBytes, int length, int menuId, bool template) {
  setMenuItemIconSize(iconBytes, length, menuId, 16, 16, template);
}

void setMenuItemIconSize(const char* iconBytes, int length, int menuId, double width, double height, bool template) {
  @autoreleasepool {
    NSData* buffer = [NSData dataWithBytes: iconBytes length:length];
    NSImage *image = [[NSImage alloc] initWithData:buffer];
    CGFloat w = width > 0 ? (CGFloat)width : 16;
    CGFloat h = height > 0 ? (CGFloat)height : 16;
    [image setSize:NSMakeSize(w, h)];
    image.template = template;
    NSNumber *mId = [NSNumber numberWithInt:menuId];
    runInMainThread(@selector(setMenuItemIcon:), @[image, (id)mId]);
  }
}

// setMenuItemImageView hands a menu item's whole row over to the image: the
// row's standard metrics (leading image inset, trailing arrow column) no
// longer box the artwork in. Pair it with menuImageViewWidth to render at the
// width the row actually grants.
void setMenuItemImageView(const char* iconBytes, int length, int menuId, double width, double height) {
  @autoreleasepool {
    NSData* buffer = [NSData dataWithBytes: iconBytes length:length];
    NSImage *image = [[NSImage alloc] initWithData:buffer];
    if (image == nil) {
      return;
    }
    CGFloat w = width > 0 ? (CGFloat)width : 16;
    CGFloat h = height > 0 ? (CGFloat)height : 16;
    [image setSize:NSMakeSize(w, h)];
    runInMainThread(@selector(setMenuItemImageView:),
                    @[image, [NSNumber numberWithInt:menuId],
                      [NSNumber numberWithDouble:w], [NSNumber numberWithDouble:h]]);
  }
}

// setMenuItemImageTips takes the tips encoded by encodeImageTips (records
// split by 0x1e, fields by 0x1f) and frees the string.
void setMenuItemImageTips(char* cspec, int menuId, double width, double height) {
  @autoreleasepool {
    NSString* all = [[NSString alloc] initWithCString:cspec encoding:NSUTF8StringEncoding];
    free(cspec);
    NSMutableArray* specs = [NSMutableArray array];
    if (all.length > 0) {
      for (NSString* rec in [all componentsSeparatedByString:@"\x1e"]) {
        NSArray* f = [rec componentsSeparatedByString:@"\x1f"];
        if (f.count != 5) {
          continue;
        }
        [specs addObject:@[@([f[0] doubleValue]), @([f[1] doubleValue]),
                           @([f[2] doubleValue]), @([f[3] doubleValue]),
                           [f[4] copy]]];
      }
    }
    runInMainThread(@selector(setMenuItemImageTips:),
                    @[specs, [NSNumber numberWithInt:menuId],
                      [NSNumber numberWithDouble:width], [NSNumber numberWithDouble:height]]);
  }
}

// menuImageViewWidth is the width the last laid-out chart row offered, or 0
// before the menu has ever been opened.
double menuImageViewWidth(void) {
  return gChartViewWidth;
}

void setTitle(char* ctitle) {
  @autoreleasepool {
    NSString* title = [[NSString alloc] initWithCString:ctitle
                                               encoding:NSUTF8StringEncoding];
    free(ctitle);
    runInMainThread(@selector(setTitle:), (id)title);
  }
}

void setTooltip(char* ctooltip) {
  @autoreleasepool {
    NSString* tooltip = [[NSString alloc] initWithCString:ctooltip
                                                 encoding:NSUTF8StringEncoding];
    free(ctooltip);
    runInMainThread(@selector(setTooltip:), (id)tooltip);
  }
}

void add_or_update_menu_item(int menuId, int parentMenuId, char* title, char* tooltip, short disabled, short checked, short isCheckable) {
  @autoreleasepool {
    MenuItem* item = [[MenuItem alloc] initWithId: menuId withParentMenuId: parentMenuId withTitle: title withTooltip: tooltip withDisabled: disabled withChecked: checked];
    free(title);
    free(tooltip);
    runInMainThread(@selector(add_or_update_menu_item:), (id)item);
  }
}

void add_separator(int menuId) {
  @autoreleasepool {
    NSNumber *mId = [NSNumber numberWithInt:menuId];
    runInMainThread(@selector(add_separator:), (id)mId);
  }
}

void hide_menu_item(int menuId) {
  @autoreleasepool {
    NSNumber *mId = [NSNumber numberWithInt:menuId];
    runInMainThread(@selector(hide_menu_item:), (id)mId);
  }
}

void show_menu_item(int menuId) {
  @autoreleasepool {
    NSNumber *mId = [NSNumber numberWithInt:menuId];
    runInMainThread(@selector(show_menu_item:), (id)mId);
  }
}

void quit() {
  @autoreleasepool {
    runInMainThread(@selector(quit), nil);
  }
}
