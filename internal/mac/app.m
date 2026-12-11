#import "recorder.h"
#import "choose.h"
#import <AppKit/AppKit.h>
#import <stdatomic.h>
#import "_cgo_export.h"

// OAApp is the menu-bar item: a dot, grey when idle and red with a running
// clock while recording, and a menu. It keeps no state of its own beyond
// what Go last told it to show.
@interface OAApp : NSObject <NSApplicationDelegate, NSMenuDelegate>
- (void)show:(BOOL)recording last:(NSString *)last note:(NSString *)note;
- (void)choices:(BOOL)open canStop:(BOOL)canStop displays:(NSArray<NSDictionary *> *)displays area:(NSString *)area window:(NSString *)window folder:(NSString *)folder live:(BOOL)live judge:(NSString *)judge;
- (BOOL)clockRunning;
@end

@implementation OAApp {
    NSStatusItem *_item;
    NSTimer *_clock;
    NSDate *_since;
    BOOL _recording;
    NSString *_last, *_note;
    BOOL _open, _canStop;
    NSArray<NSDictionary *> *_displays;
    NSString *_area, *_window, *_folder;
    BOOL _live;
    NSString *_judge;
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    _item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    NSMenu *menu = [[NSMenu alloc] init];
    menu.delegate = self;
    menu.autoenablesItems = NO;
    _item.menu = menu;
    [self draw];
    [[NSNotificationCenter defaultCenter] addObserver:self selector:@selector(screensChanged:) name:NSApplicationDidChangeScreenParametersNotification object:nil];
    OAReportDisplays();
    onairMenu(0); // the app is up
}

- (void)screensChanged:(NSNotification *)notification {
    OAReportDisplays();
}

- (void)show:(BOOL)recording last:(NSString *)last note:(NSString *)note {
    if (recording && !_recording) {
        _since = [NSDate date];
        _clock = [NSTimer scheduledTimerWithTimeInterval:1 target:self selector:@selector(draw) userInfo:nil repeats:YES];
    }
    if (!recording && _recording) {
        [_clock invalidate];
        _clock = nil;
        _since = nil;
    }
    _recording = recording;
    _last = last.length ? last : nil;
    _note = note.length ? note : nil;
    [self draw];
}

- (void)choices:(BOOL)open canStop:(BOOL)canStop displays:(NSArray<NSDictionary *> *)displays area:(NSString *)area window:(NSString *)window folder:(NSString *)folder live:(BOOL)live judge:(NSString *)judge {
    _live = live;
    _judge = judge;
    _open = open;
    _canStop = canStop;
    _displays = displays;
    _area = area.length ? area : nil;
    _window = window.length ? window : nil;
    _folder = folder.length ? folder : nil;
}

- (void)draw {
    NSMutableAttributedString *title = [[NSMutableAttributedString alloc] initWithString:@"●" attributes:@{
        NSForegroundColorAttributeName : _recording ? NSColor.systemRedColor : NSColor.tertiaryLabelColor,
        NSFontAttributeName : [NSFont systemFontOfSize:13],
    }];
    if (_recording) {
        long seconds = (long)[[NSDate date] timeIntervalSinceDate:_since];
        NSString *clock = seconds >= 3600 ? [NSString stringWithFormat:@" %ld:%02ld:%02ld", seconds / 3600, seconds / 60 % 60, seconds % 60]
                                          : [NSString stringWithFormat:@" %02ld:%02ld", seconds / 60, seconds % 60];
        [title appendAttributedString:[[NSAttributedString alloc] initWithString:clock attributes:@{
            NSFontAttributeName : [NSFont monospacedDigitSystemFontOfSize:12 weight:NSFontWeightRegular],
        }]];
    }
    _item.button.attributedTitle = title;
    _item.button.toolTip = _recording ? @"On Air is recording" : @"On Air";
}

- (BOOL)clockRunning {
    return _clock.isValid;
}

- (void)menuNeedsUpdate:(NSMenu *)menu {
    // A picked window that has closed since is reported first, so this menu
    // shows what Go makes of it: Go's answer comes back on this thread.
    if (OAForgetClosedWindow()) onairEvent(ONAIR_WINDOW_CLOSED, "");
    [menu removeAllItems];
    [self add:menu title:_canStop ? @"Stop Recording" : @"Start Recording" action:_canStop ? ONAIR_MENU_STOP : ONAIR_MENU_START enabled:_canStop || _open];
    if (_note) {
        [menu addItem:[NSMenuItem separatorItem]];
        // A long note wraps over a few lines instead of widening the menu.
        NSMutableArray<NSString *> *lines = [NSMutableArray array];
        NSMutableString *line = [NSMutableString string];
        for (NSString *word in [_note componentsSeparatedByString:@" "]) {
            if (line.length && line.length + word.length > 52) {
                [lines addObject:[line copy]];
                [line setString:@""];
            }
            [line appendFormat:line.length ? @" %@" : @"%@", word];
        }
        if (line.length) [lines addObject:[line copy]];
        for (NSString *l in lines) [self add:menu title:l action:0 enabled:NO];
    }
    [menu addItem:[NSMenuItem separatorItem]];
    [self add:menu title:@"Record" action:0 enabled:NO];
    for (NSDictionary *display in _displays) {
        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:display[@"title"] action:@selector(pick:) keyEquivalent:@""];
        item.target = self;
        item.representedObject = display[@"id"];
        item.state = [display[@"picked"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
        item.enabled = _open;
        [menu addItem:item];
    }
    [self add:menu title:@"Select Area…" action:ONAIR_MENU_AREA enabled:_open];
    if (_area) {
        [self add:menu title:_area action:0 enabled:NO].state = NSControlStateValueOn;
        [self add:menu title:@"Whole Display" action:ONAIR_MENU_WHOLE enabled:_open];
    }
    [self add:menu title:@"Select Window…" action:ONAIR_MENU_WINDOW enabled:_open];
    if (_window) [self add:menu title:_window action:0 enabled:NO].state = NSControlStateValueOn;
    // Where recordings go can be picked at any time: a recording goes to
    // the folder picked when it is handed over.
    [menu addItem:[NSMenuItem separatorItem]];
    [self add:menu title:@"Hand Recordings To" action:0 enabled:NO];
    if (_folder) [self add:menu title:_folder action:0 enabled:NO].state = NSControlStateValueOn;
    [self add:menu title:@"Choose Folder…" action:ONAIR_MENU_CHOOSE enabled:YES];
    // The live panel, which shows while recording what the call connects
    // to in On the Record, can be turned on or off at any time.
    [menu addItem:[NSMenuItem separatorItem]];
    [self add:menu title:@"Show Live Context" action:ONAIR_MENU_LIVE enabled:YES].state = _live ? NSControlStateValueOn : NSControlStateValueOff;
    // Asking a model about the call works while Live Context is on.
    NSMenuItem *local = [self add:menu title:@"Ask a local model about the call" action:ONAIR_MENU_LOCAL enabled:_live];
    local.state = [_judge isEqualToString:@"local"] ? NSControlStateValueOn : NSControlStateValueOff;
    local.indentationLevel = 1;
    local.toolTip = @"Liquid's d1-2B, on this Mac: the call's words don't leave it. Set it up once with tools/setup-models.";
    [menu addItem:[NSMenuItem separatorItem]];
    if (_last) [self add:menu title:[NSString stringWithFormat:@"Show “%@”", _last.lastPathComponent] action:ONAIR_MENU_LAST enabled:YES];
    [self add:menu title:@"Open Recordings Folder" action:ONAIR_MENU_FOLDER enabled:YES];
    [menu addItem:[NSMenuItem separatorItem]];
    [self add:menu title:@"Quit On Air" action:ONAIR_MENU_QUIT enabled:YES];
}

- (NSMenuItem *)add:(NSMenu *)menu title:(NSString *)title action:(int)action enabled:(BOOL)enabled {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title action:@selector(chosen:) keyEquivalent:@""];
    item.target = self;
    item.tag = action;
    item.enabled = enabled;
    [menu addItem:item];
    return item;
}

- (void)chosen:(NSMenuItem *)item {
    onairMenu((int)item.tag);
}

- (void)pick:(NSMenuItem *)item {
    onairPick((char *)[item.representedObject UTF8String]);
}

@end

static OAApp *app;

void onair_run(void) {
    @autoreleasepool {
        NSApplication *application = [NSApplication sharedApplication];
        application.activationPolicy = NSApplicationActivationPolicyAccessory;
        app = [[OAApp alloc] init];
        application.delegate = app;
        [application run];
    }
}

// On the main thread now, which is where a menu being opened asks Go, or
// later on it.
static void onMain(dispatch_block_t block) {
    if ([NSThread isMainThread]) {
        block();
    } else {
        dispatch_async(dispatch_get_main_queue(), block);
    }
}

// Go calls onair_show and onair_choices under its lock, in the order it
// decides, and each call carries all there is to show. One from the main
// thread is applied at once, ahead of any from other threads still on their
// way there, so those are numbered as they are asked for and dropped when a
// newer one has been applied: an older answer never replaces a newer one.
static atomic_long showsAsked, choicesAsked;
static long showsDone, choicesDone; // the newest applied, on the main thread

void onair_show(int recording, const char *last, const char *note) {
    // Go calls this from its own threads, which have no autorelease pool,
    // and what is autoreleased there stays until the thread ends, which Go's
    // threads don't.
    @autoreleasepool {
        long asked = atomic_fetch_add(&showsAsked, 1) + 1;
        NSString *l = [NSString stringWithUTF8String:last ?: ""], *n = [NSString stringWithUTF8String:note ?: ""];
        onMain(^{
            if (asked <= showsDone) return;
            showsDone = asked;
            [app show:recording != 0 last:l note:n];
        });
    }
}

void onair_choices(int open, int can_stop, const onair_choice *displays, int count, const char *area, const char *window, const char *folder, int live, const char *judge) {
    // Go calls this from its own threads, which have no autorelease pool,
    // and what is autoreleased there stays until the thread ends, which Go's
    // threads don't.
    @autoreleasepool {
        NSMutableArray<NSDictionary *> *list = [NSMutableArray array];
        for (int i = 0; i < count; i++) {
            [list addObject:@{
                @"id" : [NSString stringWithUTF8String:displays[i].id ?: ""],
                @"title" : [NSString stringWithUTF8String:displays[i].title ?: ""],
                @"picked" : @(displays[i].picked != 0),
            }];
        }
        NSString *a = [NSString stringWithUTF8String:area ?: ""], *w = [NSString stringWithUTF8String:window ?: ""];
        NSString *f = [NSString stringWithUTF8String:folder ?: ""], *j = [NSString stringWithUTF8String:judge ?: ""] ?: @"";
        long asked = atomic_fetch_add(&choicesAsked, 1) + 1;
        onMain(^{
            if (asked <= choicesDone) return;
            choicesDone = asked;
            [app choices:open != 0 canStop:can_stop != 0 displays:list area:a window:w folder:f live:live != 0 judge:j];
        });
    }
}

// Exercise the real bridge and menu without a status item or capture. Start
// the clock first so a fault's Show must actually invalidate it.
int onair_test_menu(int recording, int open, int can_stop, int *enabled, int *clock, int *quit) {
    __block int action = 0;
    dispatch_block_t run = ^{
        @autoreleasepool {
            OAApp *previous = app;
            app = [[OAApp alloc] init];
            onair_show(1, "", "");
            onair_choices(open, can_stop, NULL, 0, "", "", "", 0, "");
            onair_show(recording, "/saved/pieces", "Recording fault; quit and relaunch.");
            NSMenu *menu = [[NSMenu alloc] init];
            menu.autoenablesItems = NO;
            [app menuNeedsUpdate:menu];
            NSMenuItem *first = [menu itemAtIndex:0];
            action = (int)first.tag;
            *enabled = first.enabled;
            *clock = [app clockRunning];
            NSMenuItem *last = [menu itemAtIndex:menu.numberOfItems - 1];
            *quit = last.tag == ONAIR_MENU_QUIT && last.enabled;
            [app show:NO last:@"" note:@""];
            app = previous;
        }
    };
    if ([NSThread isMainThread]) run();
    else dispatch_sync(dispatch_get_main_queue(), run);
    return action;
}

void onair_reveal(const char *path) {
    NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
    dispatch_async(dispatch_get_main_queue(), ^{
        NSNumber *directory = nil;
        [url getResourceValue:&directory forKey:NSURLIsDirectoryKey error:nil];
        if (directory.boolValue) {
            [[NSWorkspace sharedWorkspace] openURL:url];
        } else {
            [[NSWorkspace sharedWorkspace] activateFileViewerSelectingURLs:@[ url ]];
        }
    });
}

void onair_quit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp terminate:nil];
    });
}
