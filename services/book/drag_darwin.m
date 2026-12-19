//go:build darwin && cgo && !ios
#import <AppKit/AppKit.h>
@interface HReaderPDFSource : NSObject <NSDraggingSource>
@end
@implementation HReaderPDFSource
- (NSDragOperation)draggingSession:(NSDraggingSession *)session sourceOperationMaskForDraggingContext:(NSDraggingContext)context {
    return context == NSDraggingContextOutsideApplication ? NSDragOperationCopy : NSDragOperationNone;
}
- (BOOL)ignoreModifierKeysForDraggingSession:(NSDraggingSession *)session { return YES; }
@end

int hrStartDrag(const char *json) {
    @autoreleasepool {
        NSWindow *window = NSApp.keyWindow;
        if (!window || !([NSEvent pressedMouseButtons] & 1)) return 1;
        static HReaderPDFSource *source;
        if (!source) source = [HReaderPDFSource new];
        NSView *view = window.contentView;
        NSPoint point = window.mouseLocationOutsideOfEventStream;
        NSEvent *event = [NSEvent mouseEventWithType:NSEventTypeLeftMouseDragged location:point
            modifierFlags:NSEvent.modifierFlags timestamp:NSProcessInfo.processInfo.systemUptime
            windowNumber:window.windowNumber context:nil eventNumber:0 clickCount:1 pressure:1];
        NSArray *paths = [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:json length:strlen(json)] options:0 error:nil];
        NSMutableArray *items = [NSMutableArray array];
        NSPoint cursor = [view convertPoint:point fromView:nil];
        for (NSString *path in paths) {
            NSDraggingItem *item = [[NSDraggingItem alloc] initWithPasteboardWriter:[NSURL fileURLWithPath:path]];
            NSImage *icon = [NSWorkspace.sharedWorkspace iconForFile:path];
            [item setDraggingFrame:NSMakeRect(cursor.x-24,cursor.y-24,48,48) contents:icon];
            [items addObject:item];
            [item release];
        }
        return [view beginDraggingSessionWithItems:items event:event source:source] != nil;
    }
}
