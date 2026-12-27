// Only on the build machine: a virtual Retina display, made the main one.
#import <Cocoa/Cocoa.h>
@protocol VD
- (id)initWithWidth:(unsigned)w height:(unsigned)h refreshRate:(double)r;
- (id)initWithDescriptor:(id)d;
- (BOOL)applySettings:(id)s;
@property(readonly) unsigned displayID;
@end
int main(void) {
  @autoreleasepool {
    id desc = [[NSClassFromString(@"CGVirtualDisplayDescriptor") alloc] init];
    [desc setValue:dispatch_get_main_queue() forKey:@"queue"];
    [desc setValue:@"Shots" forKey:@"name"];
    [desc setValue:@2560 forKey:@"maxPixelsWide"];
    [desc setValue:@1600 forKey:@"maxPixelsHigh"];
    [desc setValue:[NSValue valueWithSize:NSMakeSize(300, 190)] forKey:@"sizeInMillimeters"];
    [desc setValue:@1 forKey:@"serialNum"]; [desc setValue:@0x1234 forKey:@"productID"]; [desc setValue:@0x3456 forKey:@"vendorID"];
    id<VD> disp = [(id<VD>)[NSClassFromString(@"CGVirtualDisplay") alloc] initWithDescriptor:desc];
    id set = [[NSClassFromString(@"CGVirtualDisplaySettings") alloc] init];
    [set setValue:@1 forKey:@"hiDPI"];
    id mode = [(id<VD>)[NSClassFromString(@"CGVirtualDisplayMode") alloc] initWithWidth:1280 height:800 refreshRate:60];
    [set setValue:@[mode] forKey:@"modes"];
    printf("apply %d id %u\n", [disp applySettings:set], disp.displayID);
    [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:3]];
    CGDirectDisplayID d = disp.displayID, old = CGMainDisplayID();
    NSDictionary *o = @{(__bridge id)kCGDisplayShowDuplicateLowResolutionModes : @YES};
    NSArray *all = CFBridgingRelease(CGDisplayCopyAllDisplayModes(d, (__bridge CFDictionaryRef)o));
    CGDisplayModeRef best = NULL;
    for (id m in all) {
      CGDisplayModeRef r = (__bridge CGDisplayModeRef)m;
      printf("%zu %zu %zu %zu\n", CGDisplayModeGetWidth(r), CGDisplayModeGetHeight(r), CGDisplayModeGetPixelWidth(r), CGDisplayModeGetPixelHeight(r));
      if (CGDisplayModeGetPixelWidth(r) == 2 * CGDisplayModeGetWidth(r) && (!best || CGDisplayModeGetWidth(r) > CGDisplayModeGetWidth(best))) best = r;
    }
    CGDisplayConfigRef c; CGBeginDisplayConfiguration(&c);
    if (best) CGConfigureDisplayWithDisplayMode(c, d, best, NULL);
    CGConfigureDisplayOrigin(c, d, 0, 0);
    CGConfigureDisplayOrigin(c, old, 1280, 0);
    printf("configure %d best %d\n", CGCompleteDisplayConfiguration(c, kCGConfigureForSession), best != NULL);
    [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:2]];
    printf("main is virtual: %d\n", CGMainDisplayID() == d); fflush(stdout);
    [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:900]];
  }
}
