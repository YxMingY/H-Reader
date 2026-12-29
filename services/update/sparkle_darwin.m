//go:build darwin && arm64 && cgo && sparkle

#import <Cocoa/Cocoa.h>
#import <Sparkle/Sparkle.h>

@interface HRUpdateDelegate : NSObject <SPUUpdaterDelegate>
@property(copy) NSString *feed;
@property(copy) NSString *archive;
@property(copy) NSString *build;
@property BOOL beta;
@property uint64_t size;
@property(copy) void (^resume)(void);
@property BOOL failed;
@end

@implementation HRUpdateDelegate
- (NSString *)feedURLStringForUpdater:(SPUUpdater *)updater { return self.feed; }
- (NSSet *)allowedChannelsForUpdater:(SPUUpdater *)updater {
    return self.beta ? [NSSet setWithObject:@"beta"] : [NSSet set];
}
- (BOOL)updaterShouldPromptForPermissionToCheckForUpdates:(SPUUpdater *)updater { return NO; }
- (BOOL)updater:(SPUUpdater *)updater mayPerformUpdateCheck:(SPUUpdateCheck)check error:(NSError **)error {
    return check == SPUUpdateCheckUpdates;
}
- (BOOL)updater:(SPUUpdater *)updater shouldProceedWithUpdate:(SUAppcastItem *)item
    updateCheck:(SPUUpdateCheck)check error:(NSError **)error {
    BOOL valid = [item.versionString isEqual:self.build] && [item.fileURL.absoluteString isEqual:self.archive]
        && item.contentLength == self.size && [item.installationType isEqual:@"application"]
        && (self.beta ? [item.channel isEqual:@"beta"] : item.channel == nil);
    if (!valid && error) *error = [NSError errorWithDomain:@"HReaderUpdate" code:1
        userInfo:@{NSLocalizedDescriptionKey: @"更新信息与已验证的版本不一致。"}];
    return valid;
}
- (BOOL)updater:(SPUUpdater *)updater shouldDownloadReleaseNotesForUpdate:(SUAppcastItem *)item { return NO; }
// Give the webview a second opportunity to flush notes and check active work.
- (BOOL)updater:(SPUUpdater *)updater shouldPostponeRelaunchForUpdate:(SUAppcastItem *)item
    untilInvokingBlock:(void (^)(void))handler {
    self.resume = handler;
    return YES;
}
- (void)updater:(SPUUpdater *)updater didAbortWithError:(NSError *)error { self.failed = YES; }
@end

static HRUpdateDelegate *delegate;
static SPUStandardUpdaterController *controller;
static void onMain(void (^block)(void)) {
    if (NSThread.isMainThread) block();
    else dispatch_sync(dispatch_get_main_queue(), block);
}

int hrCapability(void) {
    @autoreleasepool {
        NSBundle *app = NSBundle.mainBundle;
        if (![app objectForInfoDictionaryKey:@"SUPublicEDKey"]) return 0;
        NSNumber *readOnly = nil;
        [app.bundleURL getResourceValue:&readOnly forKey:NSURLVolumeIsReadOnlyKey error:NULL];
        if (readOnly.boolValue || [app.bundlePath containsString:@"/AppTranslocation/"]) return 2;
        return 1;
    }
}

int hrStart(const char *feed, const char *archive, const char *build, long long size, int beta) {
    __block int result = 0;
    onMain(^{
        if (delegate.resume || controller.updater.sessionInProgress) { result = 2; return; }
        if (!delegate) delegate = [HRUpdateDelegate new];
        delegate.feed = [NSString stringWithUTF8String:feed];
        delegate.archive = [NSString stringWithUTF8String:archive];
        delegate.build = [NSString stringWithUTF8String:build];
        delegate.size = size;
        delegate.beta = beta;
        delegate.failed = NO;
        if (!controller) {
            controller = [[SPUStandardUpdaterController alloc] initWithStartingUpdater:NO
                updaterDelegate:delegate userDriverDelegate:nil];
            NSError *error = nil;
            if (![controller.updater startUpdater:&error]) {
                [controller release];
                controller = nil;
                return;
            }
            controller.updater.automaticallyChecksForUpdates = NO;
        }
        if (!controller.updater.canCheckForUpdates) { result = 2; return; }
        [controller checkForUpdates:nil];
        result = 1;
    });
    return result;
}

int hrState(void) {
    __block int state;
    onMain(^{
        state = delegate.resume ? 2 : controller.updater.sessionInProgress ? 1 : delegate.failed ? 3 : 0;
    });
    return state;
}

int hrResume(void) {
    __block int result = 0;
    onMain(^{
        if (!delegate.resume) return;
        void (^resume)(void) = [delegate.resume copy];
        delegate.resume = nil;
        result = 1;
        resume();
        [resume release];
    });
    return result;
}
